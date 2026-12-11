//go:build !darwin

package clipboard

import "errors"

func newPasteboard() (systemClipboard, error) {
	return nil, errors.New("clipboard sharing is only supported on macOS")
}
