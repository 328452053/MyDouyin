package core

import (
	"context"
	"errors"
	"testing"

	"douyin/internal/dy"
)

// A failed page keeps its cursor: the retry gets the page, not 列表已过期 (#267).
func TestCursorPageRetriesAfterAFailedFetch(t *testing.T) {
	calls := 0
	start := func() dy.Pager[int] {
		return func() ([]int, error) {
			calls++
			if calls == 2 {
				return nil, errors.New("offline")
			}
			return []int{calls}, nil
		}
	}
	p := newCursorPages[int]()
	ctx := context.Background()
	first, next, err := p.page(ctx, "feed", "", start)
	if err != nil || len(first) != 1 || next == "" {
		t.Fatalf("first page = %v, %q, %v", first, next, err)
	}
	if _, _, err := p.page(ctx, "feed", next, start); err == nil {
		t.Fatal("second page should fail")
	}
	got, _, err := p.page(ctx, "feed", next, start)
	if err != nil || len(got) != 1 || got[0] != 3 {
		t.Fatalf("retry = %v, %v; want [3]", got, err)
	}
}
