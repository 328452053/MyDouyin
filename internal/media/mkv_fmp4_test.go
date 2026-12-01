package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
	"time"
)

func TestEBMLPrimitives(t *testing.T) {
	// Element IDs (1..4 bytes)
	idCases := []struct {
		raw  []byte
		want uint32
		n    int
	}{
		{[]byte{0xA3}, 0xA3, 1},
		{[]byte{0x53, 0xAB}, 0x53AB, 2},
		{[]byte{0x2A, 0xD7, 0xB1}, 0x2AD7B1, 3},
		{[]byte{0x1A, 0x45, 0xDF, 0xA3}, 0x1A45DFA3, 4},
		{[]byte{0x18, 0x53, 0x80, 0x67}, 0x18538067, 4},
	}
	for _, tc := range idCases {
		got, n, ok := readEBMLID(tc.raw)
		if !ok || got != tc.want || n != tc.n {
			t.Fatalf("readEBMLID(%x) = (0x%X, %d, %v), want (0x%X, %d, true)", tc.raw, got, n, ok, tc.want, tc.n)
		}
	}

	// VINT sizes including unknown-size markers
	vintCases := []struct {
		raw     []byte
		want    uint64
		n       int
		unknown bool
	}{
		{[]byte{0x85}, 5, 1, false},
		{[]byte{0xFF}, 0x7F, 1, true},
		{[]byte{0x40, 0x80}, 128, 2, false},
		{[]byte{0x7F, 0xFF}, 0x3FFF, 2, true},
		{[]byte{0x01, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF, 0xFF}, (1 << 56) - 1, 8, true},
	}
	for _, tc := range vintCases {
		got, n, unk, ok := readEBMLVINT(tc.raw)
		if !ok || got != tc.want || n != tc.n || unk != tc.unknown {
			t.Fatalf("readEBMLVINT(%x) = (%d, %d, unk=%v, ok=%v), want (%d, %d, unk=%v, true)",
				tc.raw, got, n, unk, ok, tc.want, tc.n, tc.unknown)
		}
	}

	// Signed VINT (1-byte bias = 63)
	sv, n, ok := readEBMLSignedVINT([]byte{0x80 | 63})
	if !ok || n != 1 || sv != 0 {
		t.Fatalf("signed VINT 0: got (%d, %d, %v)", sv, n, ok)
	}
	sv, n, ok = readEBMLSignedVINT([]byte{0x80 | 53})
	if !ok || n != 1 || sv != -10 {
		t.Fatalf("signed VINT -10: got (%d, %d, %v)", sv, n, ok)
	}
	sv, n, ok = readEBMLSignedVINT([]byte{0x80 | 73})
	if !ok || n != 1 || sv != 10 {
		t.Fatalf("signed VINT +10: got (%d, %d, %v)", sv, n, ok)
	}
}

func TestSplitMKVLacedFrames(t *testing.T) {
	// 0: No lacing
	frames := splitMKVLacedFrames([]byte{1, 2, 3, 4}, 0)
	if len(frames) != 1 || !bytes.Equal(frames[0], []byte{1, 2, 3, 4}) {
		t.Fatalf("no lacing: got %v", frames)
	}

	// 1: Xiph lacing (3 frames: 260 bytes [0xFF, 0x05], 2 bytes [0x02], 3 bytes remainder)
	var xiph bytes.Buffer
	xiph.WriteByte(2) // numFrames - 1 = 2 -> 3 frames
	xiph.Write([]byte{0xFF, 0x05, 0x02})
	f0 := bytes.Repeat([]byte{'A'}, 260)
	f1 := []byte{'B', 'B'}
	f2 := []byte{'C', 'C', 'C'}
	xiph.Write(f0)
	xiph.Write(f1)
	xiph.Write(f2)
	frames = splitMKVLacedFrames(xiph.Bytes(), 1)
	if len(frames) != 3 || !bytes.Equal(frames[0], f0) || !bytes.Equal(frames[1], f1) || !bytes.Equal(frames[2], f2) {
		t.Fatalf("xiph lacing mismatch: lens=%d,%d,%d", len(frames[0]), len(frames[1]), len(frames[2]))
	}

	// 2: Fixed-size lacing (3 frames of 4 bytes each)
	fixed := append([]byte{2}, []byte("AAAABBBBCCCC")...)
	frames = splitMKVLacedFrames(fixed, 2)
	if len(frames) != 3 || string(frames[0]) != "AAAA" || string(frames[1]) != "BBBB" || string(frames[2]) != "CCCC" {
		t.Fatalf("fixed lacing mismatch: %v", frames)
	}

	// 3: EBML lacing (3 frames: 5, 3 [delta -2], 4 [remainder])
	var ebml bytes.Buffer
	ebml.WriteByte(2)          // 3 frames
	ebml.WriteByte(0x80 | 5)   // first size = 5
	ebml.WriteByte(0x80 | 61)  // signed delta = 61 - 63 = -2 -> size = 3
	ebml.WriteString("12345abcWXYZ")
	frames = splitMKVLacedFrames(ebml.Bytes(), 3)
	if len(frames) != 3 || string(frames[0]) != "12345" || string(frames[1]) != "abc" || string(frames[2]) != "WXYZ" {
		t.Fatalf("ebml lacing mismatch: %q %q %q", frames[0], frames[1], frames[2])
	}
}

func encodeTestEBML(id uint32, payload []byte) []byte {
	var idBytes []byte
	switch {
	case id <= 0xFF:
		idBytes = []byte{byte(id)}
	case id <= 0xFFFF:
		idBytes = []byte{byte(id >> 8), byte(id)}
	case id <= 0xFFFFFF:
		idBytes = []byte{byte(id >> 16), byte(id >> 8), byte(id)}
	default:
		idBytes = []byte{byte(id >> 24), byte(id >> 16), byte(id >> 8), byte(id)}
	}
	sz := len(payload)
	var szBytes []byte
	switch {
	case sz < 0x7F:
		szBytes = []byte{0x80 | byte(sz)}
	case sz < 0x3FFF:
		szBytes = []byte{0x40 | byte(sz>>8), byte(sz)}
	default:
		szBytes = []byte{0x20 | byte(sz>>16), byte(sz >> 8), byte(sz)}
	}
	out := make([]byte, 0, len(idBytes)+len(szBytes)+len(payload))
	out = append(out, idBytes...)
	out = append(out, szBytes...)
	out = append(out, payload...)
	return out
}

func TestParseMKVMetadataAndTrackSelection(t *testing.T) {
	// Build SeekHead pointing to Cues at relative offset 100000.
	seekEntry := append(
		encodeTestEBML(ebmlIDSeekID, []byte{0x1C, 0x53, 0xBB, 0x6B}),
		encodeTestEBML(ebmlIDSeekPos, []byte{0x01, 0x86, 0xA0})..., // 100000
	)
	seekHead := encodeTestEBML(ebmlIDSeek, seekEntry)
	positions := make(map[uint32]int64)
	var extra []int64
	parseMKVSeekHead(seekHead, 48, positions, &extra)
	if positions[ebmlIDCues] != 100048 {
		t.Fatalf("Cues offset = %d, want 100048", positions[ebmlIDCues])
	}

	// Build Info with TimestampScale=1000000 and Duration=12500.0 (12.5s).
	var durBytes [4]byte
	binary.BigEndian.PutUint32(durBytes[:], 0x46435000) // float32(12500.0)
	infoPayload := append(
		encodeTestEBML(ebmlIDTimestampScale, []byte{0x0F, 0x42, 0x40}),
		encodeTestEBML(ebmlIDDuration, durBytes[:])...,
	)
	tsScale, dur := parseMKVInfo(infoPayload)
	if tsScale != 1_000_000 || dur != 12500.0 {
		t.Fatalf("parseMKVInfo = (%d, %v), want (1000000, 12500)", tsScale, dur)
	}

	// Build Tracks: MJPEG cover (ignored) + HEVC primary + DTS audio (ignored) + AAC audio + UTF-8 subtitle (ignored).
	coverTrack := encodeTestEBML(ebmlIDTrackEntry, bytes.Join([][]byte{
		encodeTestEBML(ebmlIDTrackNumber, []byte{1}),
		encodeTestEBML(ebmlIDTrackType, []byte{1}),
		encodeTestEBML(ebmlIDCodecID, []byte("V_MJPEG")),
	}, nil))

	colourBox := encodeTestEBML(ebmlIDColour, bytes.Join([][]byte{
		encodeTestEBML(ebmlIDColourPrimaries, []byte{9}),      // BT.2020
		encodeTestEBML(ebmlIDTransferChar, []byte{16}),        // PQ
		encodeTestEBML(ebmlIDMatrixCoefficients, []byte{9}),   // BT.2020nc
	}, nil))
	videoBox := encodeTestEBML(ebmlIDVideo, bytes.Join([][]byte{
		encodeTestEBML(ebmlIDPixelWidth, []byte{0x0F, 0x00}),  // 3840
		encodeTestEBML(ebmlIDPixelHeight, []byte{0x08, 0x70}), // 2160
		colourBox,
	}, nil))
	hevcTrack := encodeTestEBML(ebmlIDTrackEntry, bytes.Join([][]byte{
		encodeTestEBML(ebmlIDTrackNumber, []byte{2}),
		encodeTestEBML(ebmlIDTrackType, []byte{1}),
		encodeTestEBML(ebmlIDCodecID, []byte("V_MPEGH/ISO/HEVC")),
		encodeTestEBML(ebmlIDCodecPrivate, make([]byte, 24)),
		videoBox,
	}, nil))

	dtsTrack := encodeTestEBML(ebmlIDTrackEntry, bytes.Join([][]byte{
		encodeTestEBML(ebmlIDTrackNumber, []byte{3}),
		encodeTestEBML(ebmlIDTrackType, []byte{2}),
		encodeTestEBML(ebmlIDCodecID, []byte("A_DTS")),
	}, nil))

	var srBytes [4]byte
	binary.BigEndian.PutUint32(srBytes[:], 0x473B8000) // float32(48000.0)
	audioBox := encodeTestEBML(ebmlIDAudio, bytes.Join([][]byte{
		encodeTestEBML(ebmlIDSamplingFreq, srBytes[:]),
		encodeTestEBML(ebmlIDChannels, []byte{2}),
	}, nil))
	aacTrack := encodeTestEBML(ebmlIDTrackEntry, bytes.Join([][]byte{
		encodeTestEBML(ebmlIDTrackNumber, []byte{4}),
		encodeTestEBML(ebmlIDTrackType, []byte{2}),
		encodeTestEBML(ebmlIDCodecID, []byte("A_AAC")),
		encodeTestEBML(ebmlIDCodecPrivate, []byte{0x11, 0x90}),
		audioBox,
	}, nil))

	subTrack := encodeTestEBML(ebmlIDTrackEntry, bytes.Join([][]byte{
		encodeTestEBML(ebmlIDTrackNumber, []byte{5}),
		encodeTestEBML(ebmlIDTrackType, []byte{17}),
		encodeTestEBML(ebmlIDCodecID, []byte("S_TEXT/UTF8")),
	}, nil))

	tracksPayload := bytes.Join([][]byte{coverTrack, hevcTrack, dtsTrack, aacTrack, subTrack}, nil)
	tracks := parseMKVTracks(tracksPayload)
	v, a, err := selectMKVTracks(tracks)
	if err != nil {
		t.Fatalf("selectMKVTracks: %v", err)
	}
	if v.number != 2 || v.mp4Codec != "hvc1" || v.width != 3840 || v.height != 2160 || !v.hasColour || v.transfer != 16 {
		t.Fatalf("unexpected selected video track: %+v", v)
	}
	if a == nil || a.number != 4 || a.mp4Codec != "mp4a" || a.sampleRate != 48000 || a.channels != 2 {
		t.Fatalf("unexpected selected audio track: %+v", a)
	}

	initMP4, err := buildMKVInitMP4(v, a)
	if err != nil {
		t.Fatalf("buildMKVInitMP4: %v", err)
	}
	if !bytes.Contains(initMP4, []byte("hvc1")) || !bytes.Contains(initMP4, []byte("hvcC")) || !bytes.Contains(initMP4, []byte("colr")) {
		t.Fatal("init.mp4 missing hvc1/hvcC/colr")
	}
	if !bytes.Contains(initMP4, []byte("mp4a")) || !bytes.Contains(initMP4, []byte("esds")) {
		t.Fatal("init.mp4 missing mp4a/esds")
	}
}

func generateFFmpegMKV(t *testing.T, dir, name, videoCodec string) string {
	t.Helper()
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not found in PATH")
	}
	outPath := filepath.Join(dir, name)
	args := []string{
		"-y",
		"-f", "lavfi", "-i", "testsrc2=size=320x180:rate=25:duration=8",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=8",
	}
	switch videoCodec {
	case "hevc":
		args = append(args,
			"-c:v", "libx265", "-preset", "ultrafast",
			"-x265-params", "log-level=error:keyint=50:min-keyint=50:bframes=2",
		)
	case "h264":
		args = append(args,
			"-c:v", "libx264", "-preset", "ultrafast",
			"-g", "50", "-keyint_min", "50", "-bf", "2",
		)
	default:
		t.Fatalf("unsupported codec %s", videoCodec)
	}
	args = append(args,
		"-pix_fmt", "yuv420p",
		"-c:a", "aac", "-b:a", "64k", "-ac", "2", "-ar", "48000",
		"-f", "matroska",
		outPath,
	)
	cmd := exec.Command(ffmpegPath, args...)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg %s mkv failed: %v\n%s", videoCodec, err, string(out))
	}
	return outPath
}

func serveMKVFile(t *testing.T, mkvPath string) *httptest.Server {
	t.Helper()
	data, err := os.ReadFile(mkvPath)
	if err != nil {
		t.Fatal(err)
	}
	modTime := time.Now().UTC().Truncate(time.Second)
	return httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "video/x-matroska")
		http.ServeContent(w, r, "", modTime, bytes.NewReader(data))
	}))
}

func verifyRemuxedMKVWithFFprobe(t *testing.T, dir, proxyM3U8, wantCodec string) {
	t.Helper()
	resp, err := http.Get(proxyM3U8)
	if err != nil {
		t.Fatalf("GET proxy playlist: %v", err)
	}
	plBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	pl := string(plBytes)
	if !strings.Contains(pl, "#EXT-X-VERSION:7") || !strings.Contains(pl, "#EXT-X-PLAYLIST-TYPE:VOD") {
		t.Fatalf("unexpected virtual MKV playlist:\n%s", pl)
	}
	if !strings.Contains(pl, "/init.mp4") || !strings.Contains(pl, "/mkv/0.m4s") || !strings.Contains(pl, "#EXT-X-ENDLIST") {
		t.Fatalf("virtual MKV playlist missing required directives:\n%s", pl)
	}

	var initURL string
	var segURLs []string
	for _, line := range strings.Split(pl, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "#EXT-X-MAP:URI=") {
			initURL = strings.Trim(strings.TrimPrefix(line, "#EXT-X-MAP:URI="), `"`)
		} else if strings.HasPrefix(line, "http://") {
			segURLs = append(segURLs, line)
		}
	}
	if initURL == "" || len(segURLs) == 0 {
		t.Fatalf("failed to extract initURL=%q segURLs=%v from playlist:\n%s", initURL, segURLs, pl)
	}

	var combined bytes.Buffer
	fetchInto := func(u string) {
		r, err := http.Get(u)
		if err != nil {
			t.Fatalf("GET %s: %v", u, err)
		}
		defer r.Body.Close()
		if r.StatusCode != http.StatusOK {
			body, _ := io.ReadAll(r.Body)
			t.Fatalf("GET %s: HTTP %d: %s", u, r.StatusCode, string(body))
		}
		b, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatalf("read %s: %v", u, err)
		}
		combined.Write(b)
	}
	fetchInto(initURL)
	for _, su := range segURLs {
		fetchInto(su)
	}

	outMP4 := filepath.Join(dir, "remuxed_"+wantCodec+".mp4")
	if err := os.WriteFile(outMP4, combined.Bytes(), 0644); err != nil {
		t.Fatal(err)
	}

	ffprobePath, err := exec.LookPath("ffprobe")
	if err != nil {
		t.Log("ffprobe not found, skipping ffprobe validation")
		return
	}
	out, err := exec.Command(ffprobePath,
		"-v", "error",
		"-print_format", "json",
		"-show_streams",
		outMP4,
	).CombinedOutput()
	if err != nil {
		t.Fatalf("ffprobe failed: %v\n%s", err, string(out))
	}
	var parsed struct {
		Streams []struct {
			CodecType  string `json:"codec_type"`
			CodecName  string `json:"codec_name"`
			Width      int    `json:"width"`
			Height     int    `json:"height"`
			SampleRate string `json:"sample_rate"`
		} `json:"streams"`
	}
	if err := json.Unmarshal(out, &parsed); err != nil {
		t.Fatalf("ffprobe json: %v\n%s", err, string(out))
	}
	var gotVideo, gotAudio bool
	for _, s := range parsed.Streams {
		if s.CodecType == "video" && s.CodecName == wantCodec && s.Width == 320 && s.Height == 180 {
			gotVideo = true
		}
		if s.CodecType == "audio" && s.CodecName == "aac" && s.SampleRate == "48000" {
			gotAudio = true
		}
	}
	if !gotVideo || !gotAudio {
		t.Fatalf("ffprobe did not find expected %s+aac streams: %+v", wantCodec, parsed.Streams)
	}
}

func TestMKVRemuxHEVCAndH264WithAVFoundationAndSeek(t *testing.T) {
	dir := t.TempDir()

	cases := []struct {
		name      string
		codec     string
		urlPath   string
		useClient bool
	}{
		// Mirror Baidu/Quark netdisk URL (no .mkv extension, custom Client set by TVBox).
		{name: "hevc_bframes_netdisk", codec: "hevc", urlPath: "/chunk?id=4k_hevc", useClient: true},
		// Direct .mkv URL without custom Client (exercises live_darwin.go .mkv routing).
		{name: "h264_bframes_direct", codec: "h264", urlPath: "/movie.mkv", useClient: false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			mkvPath := generateFFmpegMKV(t, dir, tc.name+".mkv", tc.codec)
			srv := serveMKVFile(t, mkvPath)
			defer srv.Close()

			streamURL := srv.URL + tc.urlPath
			opts := StreamOptions{}
			if tc.useClient {
				opts.Client = srv.Client()
			}

			// 1. Verify proxy detection, virtual HLSv7 playlist, and ffprobe validation of remuxed fMP4.
			pu, release, err := localProxy.registerOptions(context.Background(), streamURL, opts, true)
			if err != nil {
				t.Fatalf("registerOptions: %v", err)
			}
			defer release()
			if !strings.HasSuffix(pu, ".m3u8") {
				t.Fatalf("expected MKV proxy URL to end with .m3u8, got %s", pu)
			}
			verifyRemuxedMKVWithFFprobe(t, dir, pu, tc.codec)

			// 2. On macOS, prove AVFoundation natively decodes the remuxed MKV and supports Seek.
			if runtime.GOOS != "darwin" {
				t.Skip("AVFoundation test only runs on darwin")
			}
			ctx, cancel := context.WithTimeout(context.Background(), 20*time.Second)
			defer cancel()
			live, err := OpenNativeWithOptions(ctx, streamURL, opts, true)
			if err != nil {
				t.Fatalf("OpenNativeWithOptions: %v", err)
			}
			defer live.Close()

			w, h, err := live.WaitReady()
			if err != nil {
				t.Fatalf("AVFoundation WaitReady failed for %s MKV: %v", tc.codec, err)
			}
			if w != 320 || h != 180 {
				t.Fatalf("AVFoundation reported %dx%d, want 320x180", w, h)
			}
			if dur := live.Duration(); dur < 7*time.Second {
				t.Fatalf("AVFoundation Duration = %v, want >= 7s", dur)
			}

			// Exercise seeking to 4s (into a later Cluster/segment).
			live.Seek(4 * time.Second)
			seekDeadline := time.Now().Add(10 * time.Second)
			for live.Seeking() && time.Now().Before(seekDeadline) {
				time.Sleep(20 * time.Millisecond)
			}
			if live.Seeking() {
				t.Fatalf("AVFoundation Seek timed out for %s MKV", tc.codec)
			}
			pos := live.Position()
			if pos < 3*time.Second || pos > 6*time.Second {
				t.Fatalf("AVFoundation Position after Seek(4s) = %v, want ~4s", pos)
			}
			t.Logf("AVFoundation natively decoded %s MKV (%dx%d, dur=%v) and seeked to %v", tc.codec, w, h, live.Duration(), pos)
		})
	}
}

func TestMKVRemoteRangeCuesAndSegments(t *testing.T) {
	ffmpegPath, err := exec.LookPath("ffmpeg")
	if err != nil {
		t.Skip("ffmpeg not found in PATH")
	}
	dir := t.TempDir()
	outPath := filepath.Join(dir, "large.mkv")
	// Generate a >300 KiB HEVC+AAC MKV so Cues at EOF and later Clusters lie
	// strictly beyond vodHeadCacheSize (256 KiB), exercising HTTP Range fetching.
	cmd := exec.Command(ffmpegPath,
		"-y",
		"-f", "lavfi", "-i", "testsrc2=size=640x360:rate=25:duration=10",
		"-f", "lavfi", "-i", "sine=frequency=440:sample_rate=48000:duration=10",
		"-c:v", "libx265", "-preset", "ultrafast",
		"-x265-params", "log-level=error:keyint=50:min-keyint=50:bframes=2:bitrate=400",
		"-pix_fmt", "yuv420p",
		"-c:a", "aac", "-b:a", "96k", "-ac", "2", "-ar", "48000",
		"-f", "matroska",
		outPath,
	)
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("ffmpeg large mkv failed: %v\n%s", err, string(out))
	}
	data, err := os.ReadFile(outPath)
	if err != nil {
		t.Fatal(err)
	}
	if len(data) <= vodHeadCacheSize {
		t.Fatalf("expected MKV > %d bytes to test remote Cues/Range, got %d bytes", vodHeadCacheSize, len(data))
	}

	var rangeReqs int
	modTime := time.Now().UTC().Truncate(time.Second)
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if rng := r.Header.Get("Range"); rng != "" && !strings.HasPrefix(rng, "bytes=0-") {
			rangeReqs++
		}
		w.Header().Set("Content-Type", "video/x-matroska")
		http.ServeContent(w, r, "", modTime, bytes.NewReader(data))
	}))
	defer srv.Close()

	pu, release, err := localProxy.registerOptions(context.Background(), srv.URL+"/chunk?file=large", StreamOptions{Client: srv.Client()}, true)
	if err != nil {
		t.Fatalf("registerOptions: %v", err)
	}
	defer release()
	if rangeReqs == 0 {
		t.Fatal("expected HTTP Range request to fetch remote Cues beyond head buffer")
	}

	// Fetch playlist and last segment (beyond head) to verify Range cluster remuxing.
	resp, err := http.Get(pu)
	if err != nil {
		t.Fatalf("GET playlist: %v", err)
	}
	plBytes, _ := io.ReadAll(resp.Body)
	resp.Body.Close()
	pl := string(plBytes)
	var segURLs []string
	for _, line := range strings.Split(pl, "\n") {
		line = strings.TrimSpace(line)
		if strings.HasPrefix(line, "http://") {
			segURLs = append(segURLs, line)
		}
	}
	if len(segURLs) < 2 {
		t.Fatalf("expected >= 2 HLS segments for 10s MKV, got %d:\n%s", len(segURLs), pl)
	}

	beforeSeg := rangeReqs
	segResp, err := http.Get(segURLs[len(segURLs)-1])
	if err != nil {
		t.Fatalf("GET last segment: %v", err)
	}
	segBytes, _ := io.ReadAll(segResp.Body)
	segResp.Body.Close()
	if segResp.StatusCode != http.StatusOK || len(segBytes) == 0 {
		t.Fatalf("last segment HTTP %d, len=%d", segResp.StatusCode, len(segBytes))
	}
	if rangeReqs <= beforeSeg {
		t.Fatal("expected HTTP Range request for tail MKV segment")
	}
	t.Logf("MKV size=%d bytes, segments=%d, remote Range requests=%d", len(data), len(segURLs), rangeReqs)
}
