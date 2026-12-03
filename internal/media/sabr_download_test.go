package media

import (
	"bytes"
	"context"
	"encoding/binary"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A YouTube video saves as one MP4 that holds both tracks, says its
// duration, and has a fragment for each video segment (#58).
func TestDownloadSABR(t *testing.T) {
	vInit, aInit, vSegs, aSegs := makeSynthSABRMedia()
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var parts []umpPart
		parts = append(parts, buildSABRMediaParts(1, "vid-dl", 136, true, 0, 0, 0, vInit)...)
		parts = append(parts, buildSABRMediaParts(2, "vid-dl", 140, true, 0, 0, 0, aInit)...)
		for i := range 3 {
			parts = append(parts, buildSABRMediaParts(byte(10+i), "vid-dl", 136, false, i+1, int64(i*1000), 1000, vSegs[i])...)
			parts = append(parts, buildSABRMediaParts(byte(20+i), "vid-dl", 140, false, i+1, int64(i*1000), 1000, aSegs[i])...)
		}
		w.Header().Set("Content-Type", "application/vnd.yt-ump")
		_, _ = w.Write(writeUMPParts(parts))
	}))
	defer srv.Close()
	src := SABRSource{
		VideoID: "vid-dl", StreamingURL: srv.URL, UstreamerConfig: []byte("cfg"), PoToken: []byte("pot"),
		Video: SABRTrack{Itag: 136, Width: 1280, Height: 720, FPS: 30, Codecs: "avc1.4D401F"},
		Audio: &SABRTrack{Itag: 140, AudioChannels: 2, Codecs: "mp4a.40.2"},
	}
	dst := filepath.Join(t.TempDir(), "v.mp4")
	var last, whole time.Duration
	if err := DownloadSABR(context.Background(), srv.Client(), nil, src, dst, func(done, total time.Duration) { last, whole = done, total }); err != nil {
		t.Fatal(err)
	}
	if last != 3*time.Second || whole != 3*time.Second {
		t.Errorf("progress ended at %v of %v, want 3s of 3s", last, whole)
	}
	if _, err := os.Stat(dst + ".part"); !os.IsNotExist(err) {
		t.Errorf("the .part file is left: %v", err)
	}
	b, err := os.ReadFile(dst)
	if err != nil {
		t.Fatal(err)
	}
	counts := map[string]int{}
	for o := 0; o+8 <= len(b); {
		size := int(binary.BigEndian.Uint32(b[o:]))
		counts[string(b[o+4:o+8])]++
		if size < 8 {
			t.Fatalf("bad box at %d", o)
		}
		o += size
	}
	if counts["ftyp"] != 1 || counts["moov"] != 1 || counts["moof"] != 3 || counts["mdat"] != 3 {
		t.Fatalf("top-level boxes %v, want ftyp, moov and 3 moof+mdat", counts)
	}
	if n := bytes.Count(b, []byte("trak")); n != 2 {
		t.Errorf("%d tracks, want video and audio", n)
	}
	if !bytes.Contains(b, []byte("mehd")) {
		t.Error("no mehd: Media Foundation would show no duration")
	}
}
