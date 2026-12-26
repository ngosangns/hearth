package updater

import "golang.org/x/sys/unix"

// swapPaths exchanges two folders in one step: there is no moment at which
// either name is missing.
var swapPaths = func(a, b string) error { return unix.RenamexNp(a, b, unix.RENAME_SWAP) }
