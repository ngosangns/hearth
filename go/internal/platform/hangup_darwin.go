package platform

import "syscall"

// ReaderGone reports whether the reading end of the pipe or socket behind fd
// is closed, without writing to it.
func ReaderGone(fd uintptr) bool {
	queue, err := syscall.Kqueue()
	if err != nil {
		return false
	}
	defer syscall.Close(queue)
	change := []syscall.Kevent_t{{Ident: uint64(fd), Filter: syscall.EVFILT_WRITE, Flags: syscall.EV_ADD}}
	events := make([]syscall.Kevent_t, 1)
	timeout := syscall.Timespec{}
	n, err := syscall.Kevent(queue, change, events, &timeout)
	if err != nil {
		return err == syscall.EPIPE
	}
	return n == 1 && events[0].Flags&syscall.EV_EOF != 0
}
