//go:build !darwin

package updater

import "errors"

// The window app is only released for macOS.
var swapPaths = func(a, b string) error { return errors.ErrUnsupported }
