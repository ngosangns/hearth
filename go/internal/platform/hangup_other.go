//go:build !darwin && !linux

package platform

// ReaderGone is not implemented here: a follower ends on its next write.
func ReaderGone(uintptr) bool { return false }
