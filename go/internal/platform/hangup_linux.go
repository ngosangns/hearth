package platform

import "syscall"

// ReaderGone reports whether the reading end of the pipe or socket behind fd
// is closed, without writing to it.
func ReaderGone(fd uintptr) bool {
	epoll, err := syscall.EpollCreate1(0)
	if err != nil {
		return false
	}
	defer syscall.Close(epoll)
	event := syscall.EpollEvent{Fd: int32(fd)}
	if syscall.EpollCtl(epoll, syscall.EPOLL_CTL_ADD, int(fd), &event) != nil {
		return false
	}
	events := make([]syscall.EpollEvent, 1)
	n, err := syscall.EpollWait(epoll, events, 0)
	return err == nil && n == 1 && events[0].Events&(syscall.EPOLLERR|syscall.EPOLLHUP) != 0
}
