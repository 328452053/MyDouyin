//go:build !windows

package media

import (
	"context"
	"errors"
)

// ErrStoreServiceOff is Windows-only; see hevc_windows.go.
var ErrStoreServiceOff = errors.New("media: Windows Update service is off, so the Store cannot install apps")

// InstallHEVC is Windows-only: the system players elsewhere decode HEVC
// without an extension.
func InstallHEVC(context.Context, func(int)) (bool, error) {
	return false, errors.New("media: the HEVC extension install is Windows-only")
}
