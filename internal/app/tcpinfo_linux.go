package app

import (
	"encoding/binary"
	"net"
	"syscall"
	"time"
	"unsafe"
)

// tcpRTT returns the kernel's smoothed round-trip estimate for conn.
// tcpi_rtt is the microsecond field at offset 68 of Linux struct tcp_info.
func tcpRTT(conn net.Conn) time.Duration {
	tcp, ok := conn.(*net.TCPConn)
	if !ok {
		return 0
	}
	raw, err := tcp.SyscallConn()
	if err != nil {
		return 0
	}
	var info [104]byte
	size := uint32(len(info))
	var errno syscall.Errno
	if err := raw.Control(func(fd uintptr) {
		_, _, errno = syscall.Syscall6(syscall.SYS_GETSOCKOPT, fd, syscall.IPPROTO_TCP, syscall.TCP_INFO,
			uintptr(unsafe.Pointer(&info[0])), uintptr(unsafe.Pointer(&size)), 0)
	}); err != nil || errno != 0 || size < 72 {
		return 0
	}
	return time.Duration(binary.LittleEndian.Uint32(info[68:])) * time.Microsecond
}
