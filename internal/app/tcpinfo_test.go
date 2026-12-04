package app

import (
	"net"
	"testing"
	"time"
)

func TestTCPRTTOnLoopback(t *testing.T) {
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer listener.Close()
	go func() {
		if conn, err := listener.Accept(); err == nil {
			defer conn.Close()
			conn.Write([]byte("x"))
			time.Sleep(100 * time.Millisecond)
		}
	}()
	conn, err := net.Dial("tcp4", listener.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer conn.Close()
	conn.Read(make([]byte, 1))
	if rtt := tcpRTT(conn); rtt < 0 || rtt > time.Second {
		t.Fatalf("loopback RTT %v", rtt)
	}
}
