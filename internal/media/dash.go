package media

import (
	"bytes"
	"context"
	"encoding/xml"
	"errors"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"time"
)

const (
	dashMaxInitIndexBytes = 4 << 20
	dashMaxSubsegBytes    = 32 << 20
	dashAudioCacheLimit   = 8
)

// DASHTrack describes one elementary DASH stream (video or audio) backed by
// an fMP4 file with SegmentBase init and sidx byte ranges.
type DASHTrack struct {
	URLs       []string
	InitRange  string // e.g. "0-983"
	IndexRange string // e.g. "984-1527"
	Bandwidth  int
	Codecs     string
	Width      int
	Height     int
	FrameRate  string
}

// DASHSource configures a split-track DASH VOD stream bridged over the local
// loopback proxy as HLS (zero FFmpeg: HLS v7 fMP4 on macOS; on-the-fly
// sidx-aligned MPEG-TS HLS on Windows).
type DASHSource struct {
	Video       DASHTrack
	Audio       *DASHTrack
	Duration    time.Duration
	ForceMPEGTS bool // forces the MPEG-TS HLS pipeline (used by cross-platform tests)
}

type dashTrackState struct {
	track      DASHTrack
	initStart  int64
	initEnd    int64
	indexStart int64
	indexEnd   int64

	mu           sync.Mutex
	activeURLIdx int
	totalSize    int64 // real upstream entity length from Content-Range

	// Cached head bytes covering initRange (and usually indexRange too) so
	// AVPlayer's initial #EXT-X-MAP fetch returns from RAM in 0 ms.
	cacheStart int64
	cacheData  []byte

	videoRange    string // "PQ", "HLG", or ""
	audioChannels int    // detected channel count (e.g. 2)

	sidx   *SIDX
	meta   *InitTrackMeta // populated in MPEG-TS mode
	cumDur []uint64       // length = len(sidx.Refs)+1, cumulative ticks in sidx.Timescale

	// Small bounded cache of recently fetched audio subsegments for TS muxing.
	segMu    sync.Mutex
	segOrder []int
	segCache map[int][]fMP4Sample
}

type dashPlan struct {
	client  *http.Client
	headers map[string]string
	useTS   bool

	video *dashTrackState
	audio *dashTrackState

	masterM3U8 string
	videoM3U8  string
	audioM3U8  string
}

func newDASHPlan(ctx context.Context, client *http.Client, src *DASHSource, headers map[string]string) (*dashPlan, error) {
	if src == nil {
		return nil, errors.New("media: nil DASH source")
	}
	vState, err := newDASHTrackState(src.Video)
	if err != nil {
		return nil, fmt.Errorf("media: invalid DASH video track: %w", err)
	}
	var aState *dashTrackState
	if src.Audio != nil && len(src.Audio.URLs) > 0 {
		aState, err = newDASHTrackState(*src.Audio)
		if err != nil {
			// Fall back to video-only if audio track metadata is malformed.
			aState = nil
		}
	}

	useTS := src.ForceMPEGTS || runtime.GOOS == "windows"
	p := &dashPlan{
		client:  client,
		headers: headers,
		useTS:   useTS,
		video:   vState,
		audio:   aState,
	}

	// Fetch video and audio init+sidx headers concurrently.
	var (
		wg   sync.WaitGroup
		vErr error
		aErr error
	)
	wg.Add(1)
	go func() {
		defer wg.Done()
		vErr = p.initTrack(ctx, vState, useTS)
	}()
	if aState != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			aErr = p.initTrack(ctx, aState, useTS)
		}()
	}
	wg.Wait()
	if vErr != nil {
		return nil, fmt.Errorf("media: load DASH video index: %w", vErr)
	}
	if aErr != nil {
		// Degrade gracefully if optional audio fails to probe? No: missing audio
		// on a video is broken UX; surface error so caller can try fallback.
		return nil, fmt.Errorf("media: load DASH audio index: %w", aErr)
	}

	if useTS {
		if vState.meta == nil || (vState.meta.Codec != "avc" && vState.meta.Codec != "hevc") {
			return nil, fmt.Errorf("media: MPEG-TS DASH bridge requires H.264/HEVC video (got %q)", vState.track.Codecs)
		}
		p.masterM3U8 = buildTSPlaylist(vState)
	} else {
		p.masterM3U8 = buildFMP4MasterPlaylist(vState, aState)
		p.videoM3U8 = buildFMP4MediaPlaylist(vState, "video.m4s")
		if aState != nil {
			p.audioM3U8 = buildFMP4MediaPlaylist(aState, "audio.m4s")
		}
	}
	return p, nil
}

func newDASHTrackState(t DASHTrack) (*dashTrackState, error) {
	urls := make([]string, 0, len(t.URLs))
	seen := make(map[string]bool, len(t.URLs))
	for _, raw := range t.URLs {
		raw = strings.TrimSpace(raw)
		if raw == "" || seen[raw] {
			continue
		}
		u, err := url.Parse(raw)
		if err != nil || (u.Scheme != "http" && u.Scheme != "https") {
			continue
		}
		seen[raw] = true
		urls = append(urls, raw)
	}
	if len(urls) == 0 {
		return nil, errors.New("empty track URLs")
	}
	iStart, iEnd, ok1 := ParseByteRange(t.InitRange)
	xStart, xEnd, ok2 := ParseByteRange(t.IndexRange)
	if !ok1 || !ok2 {
		return nil, fmt.Errorf("missing init/index byte ranges (%q, %q)", t.InitRange, t.IndexRange)
	}
	if iEnd-iStart+1 > dashMaxInitIndexBytes || xEnd-xStart+1 > dashMaxInitIndexBytes {
		return nil, errors.New("init/index range too large")
	}
	t.URLs = urls
	return &dashTrackState{
		track:      t,
		initStart:  iStart,
		initEnd:    iEnd,
		indexStart: xStart,
		indexEnd:   xEnd,
		segCache:   make(map[int][]fMP4Sample),
	}, nil
}

func (p *dashPlan) initTrack(ctx context.Context, ts *dashTrackState, parseInit bool) error {
	// Fetch init and index ranges in 1 RTT when contiguous/nearby (standard for Bilibili DASH).
	combStart := min(ts.initStart, ts.indexStart)
	combEnd := max(ts.initEnd, ts.indexEnd)

	var (
		initBytes  []byte
		indexBytes []byte
		err        error
	)
	if combEnd-combStart+1 <= dashMaxInitIndexBytes && (combEnd-combStart) <= (ts.initEnd-ts.initStart)+(ts.indexEnd-ts.indexStart)+65536 {
		buf, ferr := p.fetchRangeFailover(ctx, ts, combStart, combEnd)
		if ferr != nil {
			return ferr
		}
		ts.cacheStart = combStart
		ts.cacheData = buf
		if int64(len(buf)) < combEnd-combStart+1 {
			return errors.New("short init+index range response")
		}
		initBytes = buf[ts.initStart-combStart : ts.initEnd-combStart+1]
		indexBytes = buf[ts.indexStart-combStart : ts.indexEnd-combStart+1]
	} else {
		initBytes, err = p.fetchRangeFailover(ctx, ts, ts.initStart, ts.initEnd)
		if err != nil {
			return err
		}
		ts.cacheStart = ts.initStart
		ts.cacheData = initBytes
		indexBytes, err = p.fetchRangeFailover(ctx, ts, ts.indexStart, ts.indexEnd)
		if err != nil {
			return err
		}
	}

	sidx, err := ParseSIDX(indexBytes, uint64(ts.indexStart))
	if err != nil {
		return err
	}
	ts.sidx = sidx
	ts.cumDur = make([]uint64, len(sidx.Refs)+1)
	var acc uint64
	for i, r := range sidx.Refs {
		acc += uint64(r.Duration)
		ts.cumDur[i+1] = acc
	}
	if parseInit {
		meta, err := ParseInitTrack(initBytes)
		if err != nil {
			return err
		}
		ts.meta = meta
	} else {
		ts.videoRange = extractInitVideoRange(initBytes)
		ts.audioChannels = extractInitAudioChannels(initBytes)
	}
	return nil
}

func (ts *dashTrackState) setTotalSize(n int64) {
	if n <= 0 {
		return
	}
	ts.mu.Lock()
	if n > ts.totalSize {
		ts.totalSize = n
	}
	ts.mu.Unlock()
}

func (ts *dashTrackState) getTotalSize() int64 {
	ts.mu.Lock()
	n := ts.totalSize
	ts.mu.Unlock()
	return n
}

func (ts *dashTrackState) orderedURLIndices() []int {
	ts.mu.Lock()
	active := ts.activeURLIdx
	ts.mu.Unlock()
	n := len(ts.track.URLs)
	out := make([]int, 0, n)
	if active >= 0 && active < n {
		out = append(out, active)
	}
	for i := range n {
		if i != active {
			out = append(out, i)
		}
	}
	return out
}

func (ts *dashTrackState) setActiveURL(idx int) {
	ts.mu.Lock()
	ts.activeURLIdx = idx
	ts.mu.Unlock()
}

func (p *dashPlan) fetchRangeFailover(ctx context.Context, ts *dashTrackState, start, end int64) ([]byte, error) {
	want := end - start + 1
	if want <= 0 || want > dashMaxSubsegBytes {
		return nil, fmt.Errorf("media: invalid DASH range %d-%d", start, end)
	}
	rangeHdr := fmt.Sprintf("bytes=%d-%d", start, end)
	var lastErr error
	for _, idx := range ts.orderedURLIndices() {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		req, err := http.NewRequestWithContext(ctx, http.MethodGet, ts.track.URLs[idx], nil)
		if err != nil {
			lastErr = err
			continue
		}
		for k, v := range p.headers {
			req.Header.Set(k, v)
		}
		req.Header.Set("Range", rangeHdr)
		resp, err := fetch(p.client, req)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode == http.StatusPartialContent {
			if total, ok := parseContentRangeTotal(resp.Header.Get("Content-Range")); ok && total > 0 {
				ts.setTotalSize(total)
			}
			body, rerr := io.ReadAll(io.LimitReader(resp.Body, want+1))
			resp.Body.Close()
			if rerr == nil && int64(len(body)) == want {
				ts.setActiveURL(idx)
				return body, nil
			}
			if rerr != nil {
				lastErr = rerr
			} else {
				lastErr = fmt.Errorf("media: short DASH range (%d/%d bytes)", len(body), want)
			}
			continue
		}
		if resp.StatusCode == http.StatusOK {
			if resp.ContentLength > 0 {
				ts.setTotalSize(resp.ContentLength)
			}
			// Rare origin ignoring Range: skip to start and read want bytes.
			if start > 0 {
				if _, derr := io.CopyN(io.Discard, resp.Body, start); derr != nil {
					resp.Body.Close()
					lastErr = derr
					continue
				}
			}
			body, rerr := io.ReadAll(io.LimitReader(resp.Body, want))
			resp.Body.Close()
			if rerr == nil && int64(len(body)) == want {
				ts.setActiveURL(idx)
				return body, nil
			}
			lastErr = rerr
			continue
		}
		resp.Body.Close()
		lastErr = fmt.Errorf("media: DASH upstream HTTP %d", resp.StatusCode)
	}
	if lastErr == nil {
		lastErr = errors.New("media: all DASH URLs failed")
	}
	return nil, lastErr
}

func (p *dashPlan) serve(ctx context.Context, w http.ResponseWriter, r *http.Request, leaf string) {
	switch {
	case leaf == "stream.m3u8":
		serveM3U8(w, r, p.masterM3U8)
	case !p.useTS && leaf == "video.m3u8":
		serveM3U8(w, r, p.videoM3U8)
	case !p.useTS && leaf == "audio.m3u8" && p.audio != nil:
		serveM3U8(w, r, p.audioM3U8)
	case !p.useTS && leaf == "video.m4s":
		p.serveM4S(ctx, w, r, p.video, "video/iso.segment")
	case !p.useTS && leaf == "audio.m4s" && p.audio != nil:
		p.serveM4S(ctx, w, r, p.audio, "audio/mp4")
	case p.useTS && strings.HasPrefix(leaf, "seg_") && strings.HasSuffix(leaf, ".ts"):
		idxStr := strings.TrimSuffix(strings.TrimPrefix(leaf, "seg_"), ".ts")
		idx, err := strconv.Atoi(idxStr)
		if err != nil || idx < 0 || idx >= len(p.video.sidx.Refs) {
			http.NotFound(w, r)
			return
		}
		p.serveTSSegment(ctx, w, r, idx)
	default:
		http.NotFound(w, r)
	}
}

func serveM3U8(w http.ResponseWriter, r *http.Request, body string) {
	w.Header().Set("Content-Type", "application/vnd.apple.mpegurl")
	w.Header().Set("Content-Length", strconv.Itoa(len(body)))
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(http.StatusOK)
	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, body)
	}
}

func (p *dashPlan) serveM4S(ctx context.Context, w http.ResponseWriter, r *http.Request, ts *dashTrackState, defaultCT string) {
	// Serve directly from cached init+index bytes when the request is a single
	// Range completely inside the cached prefix (0 ms TTFB for #EXT-X-MAP).
	if len(ts.cacheData) > 0 && (r.Method == http.MethodGet || r.Method == http.MethodHead) {
		if reqRange := r.Header.Get("Range"); strings.HasPrefix(reqRange, "bytes=") {
			if rs, re, ok := ParseByteRange(strings.TrimPrefix(reqRange, "bytes=")); ok {
				cEnd := ts.cacheStart + int64(len(ts.cacheData)) - 1
				if rs >= ts.cacheStart && re <= cEnd {
					slice := ts.cacheData[rs-ts.cacheStart : re-ts.cacheStart+1]
					total := ts.getTotalSize()
					if total <= 0 {
						total = estimatedTrackSize(ts)
					}
					w.Header().Set("Content-Type", defaultCT)
					w.Header().Set("Accept-Ranges", "bytes")
					w.Header().Set("Content-Range", fmt.Sprintf("bytes %d-%d/%d", rs, re, total))
					w.Header().Set("Content-Length", strconv.Itoa(len(slice)))
					w.Header().Set("Cache-Control", "no-store")
					w.WriteHeader(http.StatusPartialContent)
					if r.Method != http.MethodHead {
						_, _ = w.Write(slice)
					}
					return
				}
			}
		}
	}

	method := r.Method
	if method != http.MethodHead {
		method = http.MethodGet
	}

	var lastErr error
	for _, idx := range ts.orderedURLIndices() {
		if ctx.Err() != nil {
			return
		}
		upReq, err := http.NewRequestWithContext(ctx, method, ts.track.URLs[idx], nil)
		if err != nil {
			lastErr = err
			continue
		}
		for k, v := range p.headers {
			upReq.Header.Set(k, v)
		}
		// Forward only Range (never If-Range/If-None-Match) so multi-CDN mirror
		// failover never receives mismatched validator responses (200/412).
		if v := r.Header.Get("Range"); v != "" {
			upReq.Header.Set("Range", v)
		}
		resp, err := fetch(p.client, upReq)
		if err != nil {
			lastErr = err
			continue
		}
		if resp.StatusCode == http.StatusForbidden || resp.StatusCode == http.StatusNotFound ||
			resp.StatusCode == http.StatusGone || resp.StatusCode >= 500 {
			resp.Body.Close()
			lastErr = fmt.Errorf("HTTP %d", resp.StatusCode)
			continue
		}
		ts.setActiveURL(idx)
		defer resp.Body.Close()
		ct := strings.TrimSpace(resp.Header.Get("Content-Type"))
		if ct == "" || strings.EqualFold(ct, "application/octet-stream") {
			ct = defaultCT
		}
		w.Header().Set("Content-Type", ct)
		for _, h := range []string{"Content-Length", "Content-Range", "Accept-Ranges"} {
			if v := resp.Header.Get(h); v != "" {
				w.Header().Set(h, v)
			}
		}
		w.Header().Set("Cache-Control", "no-store")
		w.WriteHeader(resp.StatusCode)
		if method == http.MethodGet {
			_, _ = io.Copy(w, resp.Body)
		}
		return
	}
	if lastErr != nil {
		http.Error(w, lastErr.Error(), http.StatusBadGateway)
	} else {
		http.Error(w, "upstream unavailable", http.StatusBadGateway)
	}
}

func estimatedTrackSize(ts *dashTrackState) int64 {
	total := ts.cacheStart + int64(len(ts.cacheData))
	if ts.sidx != nil && len(ts.sidx.Refs) > 0 {
		last := ts.sidx.Refs[len(ts.sidx.Refs)-1]
		if end := int64(last.Offset + last.Size); end > total {
			total = end
		}
	}
	return total
}

func (p *dashPlan) serveTSSegment(ctx context.Context, w http.ResponseWriter, r *http.Request, segIdx int) {
	vRef := p.video.sidx.Refs[segIdx]
	vStartSec := float64(p.video.cumDur[segIdx]) / float64(p.video.sidx.Timescale)
	vEndSec := float64(p.video.cumDur[segIdx+1]) / float64(p.video.sidx.Timescale)
	isLast := segIdx == len(p.video.sidx.Refs)-1

	var (
		wg       sync.WaitGroup
		vSamples []fMP4Sample
		vErr     error
		aSamples []fMP4Sample
		aErr     error
	)

	wg.Add(1)
	go func() {
		defer wg.Done()
		raw, err := p.fetchRangeFailover(ctx, p.video, int64(vRef.Offset), int64(vRef.Offset+vRef.Size-1))
		if err != nil {
			vErr = err
			return
		}
		vSamples, vErr = ParseMoofSegment(raw, p.video.meta)
	}()

	if p.audio != nil && p.audio.sidx != nil && p.audio.meta != nil {
		wg.Add(1)
		go func() {
			defer wg.Done()
			aSamples, aErr = p.loadAudioSamplesForWindow(ctx, vStartSec, vEndSec, segIdx == 0, isLast)
		}()
	}

	wg.Wait()
	if vErr != nil {
		http.Error(w, vErr.Error(), http.StatusBadGateway)
		return
	}
	if aErr != nil {
		http.Error(w, aErr.Error(), http.StatusBadGateway)
		return
	}

	var aMeta *InitTrackMeta
	if p.audio != nil {
		aMeta = p.audio.meta
	}
	tsBytes, err := muxDASHSegmentToTS(p.video.meta, vSamples, aMeta, aSamples)
	if err != nil {
		http.Error(w, err.Error(), http.StatusInternalServerError)
		return
	}

	w.Header().Set("Content-Type", "video/mp2t")
	w.Header().Set("Cache-Control", "no-store")
	http.ServeContent(w, r, fmt.Sprintf("seg_%d.ts", segIdx), time.Time{}, bytes.NewReader(tsBytes))
}

// loadAudioSamplesForWindow fetches the overlapping audio sidx subsegments
// (using a small bounded in-memory cache so neighboring video segments share
// audio chunks without redundant CDN requests) and filters frames strictly to
// the half-open interval [winStart, winEnd) for glitch-free concatenation.
func (p *dashPlan) loadAudioSamplesForWindow(ctx context.Context, winStart, winEnd float64, isFirst, isLast bool) ([]fMP4Sample, error) {
	a := p.audio
	// Expand search window slightly when choosing which sidx refs to load so
	// elst/priming offsets never clip boundary frames.
	searchStart := max(0.0, winStart-0.5)
	searchEnd := winEnd + 0.5
	if isLast {
		searchEnd = math.MaxFloat64
	}

	var refIdxs []int
	aScale := float64(a.sidx.Timescale)
	for i := range a.sidx.Refs {
		rStart := float64(a.cumDur[i]) / aScale
		rEnd := float64(a.cumDur[i+1]) / aScale
		if rEnd >= searchStart && rStart <= searchEnd {
			refIdxs = append(refIdxs, i)
		}
	}
	if len(refIdxs) == 0 {
		return nil, nil
	}

	var filtered []fMP4Sample
	for _, ri := range refIdxs {
		samples, err := p.getAudioSubsegment(ctx, ri)
		if err != nil {
			return nil, err
		}
		for _, s := range samples {
			t := trackTimeSeconds(s.PTS, a.meta)
			if !isFirst && t < winStart {
				continue
			}
			if !isLast && t >= winEnd {
				continue
			}
			filtered = append(filtered, s)
		}
	}
	return filtered, nil
}

func (p *dashPlan) getAudioSubsegment(ctx context.Context, refIdx int) ([]fMP4Sample, error) {
	a := p.audio
	a.segMu.Lock()
	if cached, ok := a.segCache[refIdx]; ok {
		a.segMu.Unlock()
		return cached, nil
	}
	a.segMu.Unlock()

	ref := a.sidx.Refs[refIdx]
	raw, err := p.fetchRangeFailover(ctx, a, int64(ref.Offset), int64(ref.Offset+ref.Size-1))
	if err != nil {
		return nil, err
	}
	samples, err := ParseMoofSegment(raw, a.meta)
	if err != nil {
		return nil, err
	}

	a.segMu.Lock()
	if _, exists := a.segCache[refIdx]; !exists {
		if len(a.segOrder) >= dashAudioCacheLimit {
			evict := a.segOrder[0]
			a.segOrder = a.segOrder[1:]
			delete(a.segCache, evict)
		}
		a.segOrder = append(a.segOrder, refIdx)
		a.segCache[refIdx] = samples
	}
	a.segMu.Unlock()
	return samples, nil
}

func buildFMP4MasterPlaylist(v, a *dashTrackState) string {
	var b strings.Builder
	b.WriteString("#EXTM3U\n")
	b.WriteString("#EXT-X-VERSION:7\n")
	b.WriteString("#EXT-X-INDEPENDENT-SEGMENTS\n")

	bw := v.track.Bandwidth
	if bw <= 0 {
		bw = 2_000_000
	}
	var codecs []string
	if c := strings.TrimSpace(v.track.Codecs); c != "" {
		codecs = append(codecs, c)
	}
	if a != nil {
		if a.track.Bandwidth > 0 {
			bw += a.track.Bandwidth
		}
		if c := strings.TrimSpace(a.track.Codecs); c != "" {
			codecs = append(codecs, c)
		}
		ch := a.audioChannels
		if ch <= 0 {
			ch = 2
		}
		fmt.Fprintf(&b, "#EXT-X-MEDIA:TYPE=AUDIO,GROUP-ID=\"audio\",NAME=\"Audio\",DEFAULT=YES,AUTOSELECT=YES,CHANNELS=\"%d\",URI=\"audio.m3u8\"\n", ch)
	}

	fmt.Fprintf(&b, "#EXT-X-STREAM-INF:BANDWIDTH=%d,AVERAGE-BANDWIDTH=%d", bw, bw)
	if v.track.Width > 0 && v.track.Height > 0 {
		fmt.Fprintf(&b, ",RESOLUTION=%dx%d", v.track.Width, v.track.Height)
	}
	if fps := formatHLSFrameRate(v.track.FrameRate); fps != "" {
		fmt.Fprintf(&b, ",FRAME-RATE=%s", fps)
	}
	if len(codecs) > 0 {
		fmt.Fprintf(&b, `,CODECS="%s"`, strings.Join(codecs, ","))
	}
	vr := v.videoRange
	if vr == "" {
		low := strings.ToLower(strings.TrimSpace(v.track.Codecs))
		if strings.HasPrefix(low, "dvh1") || strings.HasPrefix(low, "dvhe") {
			vr = "PQ"
		}
	}
	if vr != "" {
		fmt.Fprintf(&b, ",VIDEO-RANGE=%s", vr)
	}
	if a != nil {
		b.WriteString(`,AUDIO="audio"`)
	}
	b.WriteString("\nvideo.m3u8\n")
	return b.String()
}

func buildFMP4MediaPlaylist(ts *dashTrackState, mediaURI string) string {
	targetDur := maxSegmentDurationCeil(ts.sidx)
	initLen := ts.initEnd - ts.initStart + 1

	var b strings.Builder
	b.Grow(256 + len(ts.sidx.Refs)*64)
	b.WriteString("#EXTM3U\n")
	b.WriteString("#EXT-X-VERSION:7\n")
	fmt.Fprintf(&b, "#EXT-X-TARGETDURATION:%d\n", targetDur)
	b.WriteString("#EXT-X-MEDIA-SEQUENCE:0\n")
	b.WriteString("#EXT-X-PLAYLIST-TYPE:VOD\n")
	b.WriteString("#EXT-X-INDEPENDENT-SEGMENTS\n")
	fmt.Fprintf(&b, "#EXT-X-MAP:URI=%q,BYTERANGE=\"%d@%d\"\n", mediaURI, initLen, ts.initStart)

	scale := float64(ts.sidx.Timescale)
	for _, ref := range ts.sidx.Refs {
		dur := float64(ref.Duration) / scale
		fmt.Fprintf(&b, "#EXTINF:%.6f,\n", dur)
		fmt.Fprintf(&b, "#EXT-X-BYTERANGE:%d@%d\n", ref.Size, ref.Offset)
		b.WriteString(mediaURI)
		b.WriteByte('\n')
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return b.String()
}

func buildTSPlaylist(v *dashTrackState) string {
	targetDur := maxSegmentDurationCeil(v.sidx)
	var b strings.Builder
	b.Grow(192 + len(v.sidx.Refs)*32)
	b.WriteString("#EXTM3U\n")
	b.WriteString("#EXT-X-VERSION:3\n")
	fmt.Fprintf(&b, "#EXT-X-TARGETDURATION:%d\n", targetDur)
	b.WriteString("#EXT-X-MEDIA-SEQUENCE:0\n")
	b.WriteString("#EXT-X-PLAYLIST-TYPE:VOD\n")

	scale := float64(v.sidx.Timescale)
	for i, ref := range v.sidx.Refs {
		dur := float64(ref.Duration) / scale
		fmt.Fprintf(&b, "#EXTINF:%.6f,\n", dur)
		fmt.Fprintf(&b, "seg_%d.ts\n", i)
	}
	b.WriteString("#EXT-X-ENDLIST\n")
	return b.String()
}

func maxSegmentDurationCeil(s *SIDX) int {
	maxSec := 1.0
	if s != nil && s.Timescale > 0 {
		scale := float64(s.Timescale)
		for _, r := range s.Refs {
			if d := float64(r.Duration) / scale; d > maxSec {
				maxSec = d
			}
		}
	}
	return max(1, int(math.Ceil(maxSec)))
}

func formatHLSFrameRate(raw string) string {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return ""
	}
	if numStr, denStr, ok := strings.Cut(raw, "/"); ok {
		num, err1 := strconv.ParseFloat(strings.TrimSpace(numStr), 64)
		den, err2 := strconv.ParseFloat(strings.TrimSpace(denStr), 64)
		if err1 == nil && err2 == nil && den > 0 && num > 0 {
			return fmt.Sprintf("%.3f", num/den)
		}
		return ""
	}
	if v, err := strconv.ParseFloat(raw, 64); err == nil && v > 0 {
		return fmt.Sprintf("%.3f", v)
	}
	return ""
}

type mpdDoc struct {
	Duration string      `xml:"mediaPresentationDuration,attr"`
	BaseURLs []string    `xml:"BaseURL"`
	Periods  []mpdPeriod `xml:"Period"`
}

type mpdPeriod struct {
	Duration       string             `xml:"duration,attr"`
	BaseURLs       []string           `xml:"BaseURL"`
	AdaptationSets []mpdAdaptationSet `xml:"AdaptationSet"`
}

type mpdAdaptationSet struct {
	ContentType       string                `xml:"contentType,attr"`
	MimeType          string                `xml:"mimeType,attr"`
	Codecs            string                `xml:"codecs,attr"`
	Width             int                   `xml:"width,attr"`
	Height            int                   `xml:"height,attr"`
	FrameRate         string                `xml:"frameRate,attr"`
	BaseURLs          []string              `xml:"BaseURL"`
	SegmentBase       *mpdSegmentBase       `xml:"SegmentBase"`
	ContentComponents []mpdContentComponent `xml:"ContentComponent"`
	Representations   []mpdRepresentation   `xml:"Representation"`
}

type mpdContentComponent struct {
	ContentType string `xml:"contentType,attr"`
}

type mpdRepresentation struct {
	ID          string          `xml:"id,attr"`
	Bandwidth   int             `xml:"bandwidth,attr"`
	Codecs      string          `xml:"codecs,attr"`
	MimeType    string          `xml:"mimeType,attr"`
	Width       int             `xml:"width,attr"`
	Height      int             `xml:"height,attr"`
	FrameRate   string          `xml:"frameRate,attr"`
	BaseURLs    []string        `xml:"BaseURL"`
	SegmentBase *mpdSegmentBase `xml:"SegmentBase"`
}

type mpdSegmentBase struct {
	IndexRange     string `xml:"indexRange,attr"`
	Initialization *struct {
		Range string `xml:"range,attr"`
	} `xml:"Initialization"`
}

// parseMPD extracts the best native-compatible video track and AAC audio track
// from an ISO-BMFF on-demand DASH MPD (SegmentBase + Initialization ranges) so
// it can be bridged through newDASHPlan on both macOS and Windows.
func parseMPD(data []byte, manifestURL *url.URL) (*DASHSource, error) {
	var doc mpdDoc
	if err := xml.Unmarshal(bytes.TrimPrefix(bytes.TrimSpace(data), []byte("\ufeff")), &doc); err != nil {
		return nil, fmt.Errorf("media: invalid DASH MPD: %w", err)
	}
	dur := parseISODuration(doc.Duration)
	mpdBases := resolveMPDBases([]*url.URL{manifestURL}, doc.BaseURLs)

	var videos []DASHTrack
	var audios []DASHTrack

	for _, period := range doc.Periods {
		if dur <= 0 {
			dur = parseISODuration(period.Duration)
		}
		periodBases := resolveMPDBases(mpdBases, period.BaseURLs)
		for _, as := range period.AdaptationSets {
			asBases := resolveMPDBases(periodBases, as.BaseURLs)
			asKind := mpdMediaKind(as.ContentType, as.MimeType, as.Codecs, as.ContentComponents)
			for _, rep := range as.Representations {
				seg := rep.SegmentBase
				if seg == nil {
					seg = as.SegmentBase
				}
				if seg == nil || seg.Initialization == nil {
					continue
				}
				initRange := strings.TrimSpace(seg.Initialization.Range)
				indexRange := strings.TrimSpace(seg.IndexRange)
				if _, _, ok := ParseByteRange(initRange); !ok {
					continue
				}
				if _, _, ok := ParseByteRange(indexRange); !ok {
					continue
				}
				repBases := resolveMPDBases(asBases, rep.BaseURLs)
				urls := make([]string, 0, len(repBases))
				for _, u := range repBases {
					if u != nil && (u.Scheme == "http" || u.Scheme == "https") {
						urls = append(urls, u.String())
					}
				}
				if len(urls) == 0 {
					continue
				}
				codecs := firstNonEmptyStr(rep.Codecs, as.Codecs)
				mimeType := firstNonEmptyStr(rep.MimeType, as.MimeType)
				kind := asKind
				if kind == "" {
					kind = mpdMediaKind("", mimeType, codecs, nil)
				}
				w, h := rep.Width, rep.Height
				if w == 0 {
					w = as.Width
				}
				if h == 0 {
					h = as.Height
				}
				track := DASHTrack{
					URLs:       urls,
					InitRange:  initRange,
					IndexRange: indexRange,
					Bandwidth:  rep.Bandwidth,
					Codecs:     codecs,
					Width:      w,
					Height:     h,
					FrameRate:  firstNonEmptyStr(rep.FrameRate, as.FrameRate),
				}
				switch kind {
				case "video":
					videos = append(videos, track)
				case "audio":
					audios = append(audios, track)
				}
			}
		}
		if len(videos) > 0 {
			break // first Period carrying playable tracks
		}
	}

	video, ok := pickMPDVideo(videos)
	if !ok {
		return nil, errors.New("media: unsupported DASH manifest (no SegmentBase video track)")
	}
	src := &DASHSource{
		Video:    video,
		Duration: dur,
	}
	if audio, ok := pickMPDAudio(audios); ok {
		src.Audio = &audio
	}
	return src, nil
}

func resolveMPDBases(parents []*url.URL, rawBases []string) []*url.URL {
	if len(rawBases) == 0 {
		return parents
	}
	var out []*url.URL
	seen := make(map[string]bool, len(rawBases))
	for _, raw := range rawBases {
		raw = strings.TrimSpace(raw)
		if raw == "" {
			continue
		}
		ref, err := url.Parse(raw)
		if err != nil {
			continue
		}
		if ref.IsAbs() {
			s := ref.String()
			if !seen[s] {
				seen[s] = true
				out = append(out, ref)
			}
			continue
		}
		for _, p := range parents {
			if p == nil {
				continue
			}
			res := p.ResolveReference(ref)
			s := res.String()
			if !seen[s] {
				seen[s] = true
				out = append(out, res)
			}
		}
	}
	if len(out) == 0 {
		return parents
	}
	return out
}

func mpdMediaKind(contentType, mimeType, codecs string, comps []mpdContentComponent) string {
	check := func(s string) string {
		s = strings.ToLower(strings.TrimSpace(s))
		switch {
		case s == "video" || strings.HasPrefix(s, "video/"):
			return "video"
		case s == "audio" || strings.HasPrefix(s, "audio/"):
			return "audio"
		}
		return ""
	}
	if k := check(contentType); k != "" {
		return k
	}
	for _, c := range comps {
		if k := check(c.ContentType); k != "" {
			return k
		}
	}
	if k := check(mimeType); k != "" {
		return k
	}
	c := strings.ToLower(strings.TrimSpace(codecs))
	switch {
	case strings.HasPrefix(c, "avc"), strings.HasPrefix(c, "hvc"), strings.HasPrefix(c, "hev"),
		strings.HasPrefix(c, "av01"), strings.HasPrefix(c, "vp09"), strings.HasPrefix(c, "vp9"):
		return "video"
	case strings.HasPrefix(c, "mp4a"), strings.HasPrefix(c, "opus"),
		strings.HasPrefix(c, "ac-3"), strings.HasPrefix(c, "ec-3"), strings.HasPrefix(c, "flac"):
		return "audio"
	}
	return ""
}

func mpdVideoCodecRank(codecs string) int {
	c := strings.ToLower(strings.TrimSpace(codecs))
	switch {
	case strings.HasPrefix(c, "avc1"), strings.HasPrefix(c, "avc3"):
		return 3
	case strings.HasPrefix(c, "hvc1"):
		return 2
	case strings.HasPrefix(c, "hev1"):
		return 1
	default:
		return 0
	}
}

func pickMPDVideo(tracks []DASHTrack) (DASHTrack, bool) {
	if len(tracks) == 0 {
		return DASHTrack{}, false
	}
	hasNative := false
	for _, t := range tracks {
		if mpdVideoCodecRank(t.Codecs) > 0 {
			hasNative = true
			break
		}
	}
	bestIdx := -1
	for i, t := range tracks {
		r := mpdVideoCodecRank(t.Codecs)
		if hasNative && r == 0 {
			continue
		}
		if bestIdx < 0 {
			bestIdx = i
			continue
		}
		b := tracks[bestIdx]
		br := mpdVideoCodecRank(b.Codecs)
		if t.Height != b.Height {
			if t.Height > b.Height {
				bestIdx = i
			}
			continue
		}
		if r != br {
			if r > br {
				bestIdx = i
			}
			continue
		}
		if t.Bandwidth > b.Bandwidth {
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return DASHTrack{}, false
	}
	return tracks[bestIdx], true
}

func pickMPDAudio(tracks []DASHTrack) (DASHTrack, bool) {
	if len(tracks) == 0 {
		return DASHTrack{}, false
	}
	isAAC := func(codecs string) bool {
		return strings.HasPrefix(strings.ToLower(strings.TrimSpace(codecs)), "mp4a")
	}
	hasAAC := false
	for _, t := range tracks {
		if isAAC(t.Codecs) {
			hasAAC = true
			break
		}
	}
	bestIdx := -1
	for i, t := range tracks {
		if hasAAC && !isAAC(t.Codecs) {
			continue
		}
		if bestIdx < 0 || t.Bandwidth > tracks[bestIdx].Bandwidth {
			bestIdx = i
		}
	}
	if bestIdx < 0 {
		return DASHTrack{}, false
	}
	return tracks[bestIdx], true
}

func parseISODuration(s string) time.Duration {
	s = strings.ToUpper(strings.TrimSpace(s))
	if !strings.HasPrefix(s, "PT") {
		return 0
	}
	s = s[2:]
	var total float64
	numStart := 0
	for i := 0; i < len(s); i++ {
		c := s[i]
		if (c >= '0' && c <= '9') || c == '.' {
			continue
		}
		v, err := strconv.ParseFloat(s[numStart:i], 64)
		numStart = i + 1
		if err != nil || v < 0 {
			return 0
		}
		switch c {
		case 'H':
			total += v * 3600
		case 'M':
			total += v * 60
		case 'S':
			total += v
		}
	}
	if total <= 0 {
		return 0
	}
	return time.Duration(total * float64(time.Second))
}

func firstNonEmptyStr(vals ...string) string {
	for _, v := range vals {
		if v = strings.TrimSpace(v); v != "" {
			return v
		}
	}
	return ""
}
