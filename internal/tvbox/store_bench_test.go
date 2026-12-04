package tvbox

import (
	"fmt"
	"testing"
	"time"
)

func BenchmarkSaveHistory(b *testing.B) {
	dir := b.TempDir()
	s := NewStore(dir)
	entry := HistoryEntry{SiteKey: "site", Title: "Playback checkpoint", UpdatedAt: time.Unix(1700000000, 0)}
	for i := range maxHistory {
		entry.VodID = fmt.Sprint(i)
		if err := s.SaveHistory(entry); err != nil {
			b.Fatal(err)
		}
	}
	b.ReportAllocs()
	for b.Loop() {
		entry.Position += time.Second
		if err := s.SaveHistory(entry); err != nil {
			b.Fatal(err)
		}
	}
	if err := s.Flush(); err != nil {
		b.Fatal(err)
	}
	got := NewStore(dir).History()
	if len(got) != maxHistory || got[0] != entry {
		b.Fatal("wrong saved history")
	}
}
