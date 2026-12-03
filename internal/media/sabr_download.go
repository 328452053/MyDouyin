package media

import (
	"context"
	"errors"
	"net/http"
	"os"
	"time"
)

// DownloadSABR saves src's video with its audio muxed in to dst, an MP4 of
// one fragment for each of the video's segments, as the Windows bridge cuts
// them for MPEG-TS. progress hears how far it has got of the whole. The file
// appears at dst only once complete.
func DownloadSABR(ctx context.Context, client *http.Client, headers map[string]string, src SABRSource, dst string, progress func(done, total time.Duration)) error {
	if src.Live {
		return errors.New("media: a live stream has no end to download to")
	}
	src.ForceMPEGTS = true // parses both inits into the sample metadata the mux reads
	p, err := newSABRPlan(ctx, ctx, client, &src, headers)
	if err != nil {
		return err
	}
	var aInit []byte
	var aMeta *InitTrackMeta
	if p.audio != nil {
		aInit, aMeta = p.audio.initData, p.audio.meta
	}
	n, cum := p.video.numSegs, p.video.cumDurSec
	total := time.Duration(cum[n] * float64(time.Second))
	init, err := buildDASHMuxedInit(p.video.initData, p.video.meta, aInit, aMeta, src.Video.Width, src.Video.Height, total)
	if err != nil {
		return err
	}

	part := dst + ".part"
	f, err := os.Create(part)
	if err != nil {
		return err
	}
	defer os.Remove(part) // gone once renamed; left behind only by a failure
	defer f.Close()
	if _, err := f.Write(init); err != nil {
		return err
	}
	for i := range n {
		raw, err := p.getSegment(ctx, p.video, i+1)
		if err != nil {
			return err
		}
		vSamples, err := ParseMoofSegment(raw, p.video.meta)
		if err != nil {
			return err
		}
		var aSamples []fMP4Sample
		if aMeta != nil {
			if aSamples, err = p.loadAudioSamplesForWindow(ctx, cum[i], cum[i+1], i == 0, i == n-1); err != nil {
				return err
			}
		}
		frag, err := muxDASHSegmentToFMP4(uint32(i+1), p.video.meta, vSamples, aMeta, aSamples)
		if err != nil {
			return err
		}
		if _, err := f.Write(frag); err != nil {
			return err
		}
		if progress != nil {
			progress(time.Duration(cum[i+1]*float64(time.Second)), total)
		}
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(part, dst)
}
