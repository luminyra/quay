package app

import (
	"errors"
	"net"
	"os"
	"testing"
	"time"
)

// A read that ends a moment before the time that quay waits until has waited
// for it: clocks are corrected meanwhile. One that net/http interrupts at once
// has not.
func TestLingerEndsEarly(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer l.Close()
	peer, err := net.Dial("tcp", l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer peer.Close()
	accepted, err := l.Accept()
	if err != nil {
		t.Fatal(err)
	}
	defer accepted.Close()
	c := &proxyConn{TCPConn: accepted.(*net.TCPConn), leave: func() {}}
	read := func(deadline time.Time) {
		t.Helper()
		_ = c.SetReadDeadline(deadline)
		if _, err := c.Read(make([]byte, 1)); !errors.Is(err, os.ErrDeadlineExceeded) {
			t.Fatal(err)
		}
	}
	until := time.Now().Add(300 * time.Millisecond)
	c.Linger(until)
	read(time.Unix(1, 0))
	if c.unsent.Load() {
		t.Fatal("an interrupted read counts as the end of the wait")
	}
	read(until.Add(-5 * time.Millisecond))
	if !c.unsent.Load() {
		t.Fatal("the wait has no end")
	}
}
