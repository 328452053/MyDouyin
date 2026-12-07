// Copyright 2026 MyDouyin Authors
// SPDX-License-Identifier: Apache-2.0

package app

import (
	"github.com/egoist/mygo/ui"

	"douyin/internal/fq"
)

// fqHGLinkState holds Hongguo short-drama adaptation lookup state inside fqApp.
type fqHGLinkState struct{}

func (a *app) fqRecordHubProgress(entry fq.ShelfItem) {}

func (a *app) fqRecordHubSearch(query string) {}

func (a *app) fqDetailAdaptationActions(c *ui.Context, d fq.BookDetail) {}

func (a *app) fqSweepImages() {
	if a.fq != nil && a.fq.img != nil {
		a.fq.img.sweep()
	}
}
