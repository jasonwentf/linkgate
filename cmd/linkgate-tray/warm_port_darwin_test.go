//go:build darwin && cgo

package main

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/http"
	"testing"
	"time"

	"golang.org/x/sys/unix"
)

func TestDarwinWarmHTTPPort(t *testing.T) {
	for _, tc := range []struct{ network, address string }{{"tcp4", "127.0.0.1:0"}, {"tcp6", "[::1]:0"}} {
		t.Run(tc.network, func(t *testing.T) {
			tcp, err := net.Listen(tc.network, tc.address)
			if err != nil {
				t.Fatal(err)
			}
			defer tcp.Close()
			addr := tcp.Addr().String()
			s := &http.Server{Handler: http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
				w.Header().Set("Connection", "close")
				_, _ = io.WriteString(w, "fixture")
			})}
			done := make(chan error, 1)
			go func() { done <- s.Serve(tcp) }()
			defer s.Close()
			c, err := net.DialTimeout(tc.network, addr, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer c.Close()
			if err := c.SetDeadline(time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			if _, err := io.WriteString(c, "GET / HTTP/1.1\r\nHost: fixture\r\n\r\n"); err != nil {
				t.Fatal(err)
			}
			br := bufio.NewReader(c)
			resp, err := http.ReadResponse(br, nil)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := io.Copy(io.Discard, resp.Body); err != nil {
				t.Fatal(err)
			}
			_ = resp.Body.Close()
			// Server must send FIN first. The client's FIN puts the server in TIME_WAIT.
			if _, err := br.ReadByte(); err != io.EOF {
				t.Fatalf("server did not actively close: %v", err)
			}
			if err := s.Close(); err != nil {
				t.Fatal(err)
			}
			if err := <-done; !errors.Is(err, http.ErrServerClosed) {
				t.Fatal(err)
			}
			if darwinResumePortsFree([]string{addr}) {
				t.Fatal("server FIN_WAIT before peer close was accepted")
			}
			if err := c.Close(); err != nil {
				t.Fatal(err)
			}
			var rawErr error
			unavailable := darwinPortUnavailableWith(addr, func(family int, sa unix.Sockaddr) error {
				rawErr = darwinExclusiveBind(family, sa)
				return rawErr
			})
			if !unavailable || !errors.Is(rawErr, unix.EADDRINUSE) {
				t.Fatalf("old exclusive bind: unavailable=%v error=%v", unavailable, rawErr)
			}
			// close(2) need not wait for the peer's FIN to be processed. Allow
			// this fixture to settle; the production check still rejects FIN_WAIT.
			waitForWarmRecovery(t, []string{addr})
			if !darwinPortUnavailable(addr) {
				t.Fatal("silent preflight accepted TIME_WAIT")
			}
			// Use a distinct, freshly released management port so the warm port
			// is actually checked as a forwarding service.
			other, err := net.Listen(tc.network, tc.address)
			if err != nil {
				t.Fatal(err)
			}
			otherAddr := other.Addr().String()
			if err := other.Close(); err != nil {
				t.Fatal(err)
			}
			waitForWarmRecovery(t, []string{otherAddr, addr})
			_, port, _ := net.SplitHostPort(addr)
			wild := "0.0.0.0"
			if tc.network == "tcp6" {
				wild = "::"
			}
			if darwinResumePortsFree([]string{net.JoinHostPort(wild, port)}) {
				t.Fatal("wildcard address unexpectedly got the management exception")
			}
			rebound, err := net.Listen(tc.network, addr)
			if err != nil {
				t.Fatalf("Go listener failed: %v", err)
			}
			defer rebound.Close()
			if darwinResumePortsFree([]string{addr}) {
				t.Fatal("TIME_WAIT mixed with a live listener was accepted")
			}
			t.Log("existing preflight: EADDRINUSE; identical Go TCP listen: success")
			if err := rebound.Close(); err != nil {
				t.Fatal(err)
			}
			// A second socket can bind a TIME_WAIT port with SO_REUSEADDR.
			// The validator must reject this combination even before listen(2).
			family, sa := warmBoundSocket(t, addr, true)
			if darwinTimeWaitOnly(family, sa) || darwinResumePortsFree([]string{addr}) {
				t.Fatal("TIME_WAIT mixed with a bound-only socket was accepted")
			}
		})
	}
}

func waitForWarmRecovery(t *testing.T, addresses []string) {
	t.Helper()
	deadline := time.Now().Add(time.Second)
	for !darwinResumePortsFree(addresses) {
		if time.Now().After(deadline) {
			t.Fatal("explicit recovery did not accept the settled TIME_WAIT")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

func warmBoundSocket(t *testing.T, addr string, reuse bool) (int, unix.Sockaddr) {
	t.Helper()
	var family int
	var bound unix.Sockaddr
	if darwinPortUnavailableWith(addr, func(f int, sa unix.Sockaddr) error {
		fd, err := unix.Socket(f, unix.SOCK_STREAM, unix.IPPROTO_TCP)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { unix.Close(fd) })
		if reuse {
			if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_REUSEADDR, 1); err != nil {
				t.Fatal(err)
			}
		}
		if err := unix.Bind(fd, sa); err != nil {
			t.Fatal(err)
		}
		family, bound = f, sa
		return nil
	}) {
		t.Fatal("could not set up a bound-only socket")
	}
	return family, bound
}

func TestDarwinWarmRejectsLiveSockets(t *testing.T) {
	for _, host := range []string{"127.0.0.1", "0.0.0.0"} {
		t.Run(host, func(t *testing.T) {
			listener, err := net.Listen("tcp4", net.JoinHostPort(host, "0"))
			if err != nil {
				t.Fatal(err)
			}
			defer listener.Close()
			_, port, _ := net.SplitHostPort(listener.Addr().String())
			addr := net.JoinHostPort("127.0.0.1", port)
			if darwinResumePortsFree([]string{addr}) {
				t.Fatal("active listener was accepted")
			}
			client, err := net.DialTimeout("tcp4", addr, time.Second)
			if err != nil {
				t.Fatal(err)
			}
			defer client.Close()
			if err := listener.(*net.TCPListener).SetDeadline(time.Now().Add(time.Second)); err != nil {
				t.Fatal(err)
			}
			server, err := listener.Accept()
			if err != nil {
				t.Fatal(err)
			}
			defer server.Close()
			if err := listener.Close(); err != nil {
				t.Fatal(err)
			}
			if darwinResumePortsFree([]string{addr}) {
				t.Fatal("active connection without a listener was accepted")
			}
		})
	}
}

func TestDarwinWarmBindFailsClosed(t *testing.T) {
	for _, tc := range []struct {
		name              string
		initial, reuseErr error
		proof             bool
		checks, rebinds   int
		want              error
	}{
		{"available", nil, nil, true, 0, 0, nil},
		{"unrelated error", unix.EACCES, nil, true, 0, 0, unix.EACCES},
		{"missing or mixed evidence", unix.EADDRINUSE, nil, false, 1, 0, unix.EADDRINUSE},
		{"changed before rebind", unix.EADDRINUSE, unix.EADDRINUSE, true, 1, 1, unix.EADDRINUSE},
		{"unknown rebind error", unix.EADDRINUSE, unix.EINVAL, true, 1, 1, unix.EINVAL},
		{"proven reusable", unix.EADDRINUSE, nil, true, 1, 1, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			checks, rebinds := 0, 0
			err := darwinResumeBindWith(unix.AF_INET, &unix.SockaddrInet4{},
				func(int, unix.Sockaddr) error { return tc.initial },
				func(int, unix.Sockaddr) bool { checks++; return tc.proof },
				func(int, unix.Sockaddr) error { rebinds++; return tc.reuseErr })
			if err != tc.want || checks != tc.checks || rebinds != tc.rebinds {
				t.Fatalf("err=%v, checks=%d, rebinds=%d", err, checks, rebinds)
			}
		})
	}
}
