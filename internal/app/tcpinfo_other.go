//go:build !linux

package app

import (
	"net"
	"time"
)

func tcpRTT(net.Conn) time.Duration { return 0 }
