//go:build darwin

package main

import (
	"net"
	"strconv"
	"strings"

	"golang.org/x/sys/unix"
)

// Vacancy requires a successful exclusive bind, not a refusal from HTTP or
// even TCP. No connection is sent and the socket never enters listen mode.
func darwinPortUnavailable(addr string) bool {
	return darwinPortUnavailableWith(addr, darwinExclusiveBind)
}

func darwinExclusiveBind(family int, address unix.Sockaddr) error {
	fd, err := unix.Socket(family, unix.SOCK_STREAM, unix.IPPROTO_TCP)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	unix.CloseOnExec(fd)
	return unix.Bind(fd, address)
}

func darwinPortUnavailableWith(addr string, bind func(int, unix.Sockaddr) error) bool {
	return darwinPortUnavailableFor(addr, false, bind)
}

func darwinPortUnavailableFor(addr string, forwarding bool, bind func(int, unix.Sockaddr) error) bool {
	host, port, err := net.SplitHostPort(addr)
	p, portErr := strconv.Atoi(port)
	if err != nil || portErr != nil || p < 1 || p > 65535 {
		return true
	}
	probe := func(host string) bool {
		ip := net.ParseIP(host)
		if ip == nil || (!forwarding && !ip.IsLoopback() && !ip.IsUnspecified()) {
			return true
		}
		if v4 := ip.To4(); v4 != nil {
			return bind(unix.AF_INET, &unix.SockaddrInet4{Port: p, Addr: [4]byte(v4)}) != nil
		}
		return bind(unix.AF_INET6, &unix.SockaddrInet6{Port: p, Addr: [16]byte(ip.To16())}) != nil
	}
	switch {
	case host == "":
		return probe("0.0.0.0") || probe("::")
	case strings.EqualFold(host, "localhost"):
		return probe("127.0.0.1") || probe("::1")
	default:
		return probe(host)
	}
}

func (t *tray) bootstrapPortUnavailable(check func(string) bool) bool {
	listen := t.settings.adminListen
	if listen == "" {
		listen = t.settings.adminAddr
	}
	if check(listen) {
		return true
	}
	if override := t.settings.adminAddr; override != "" && override != listen && check(override) {
		return true
	}
	active := t.activeSettings.adminAddr
	return active != "" && active != listen && active != t.settings.adminAddr && check(active)
}
