//go:build darwin && cgo

package main

/*
#include <errno.h>
#include <sys/types.h>
#include <sys/socket.h>
#include <sys/socketvar.h>
#include <sys/sysctl.h>
#include <netinet/in.h>
#include <netinet/in_pcb.h>
#include <netinet/tcp_var.h>
#include <netinet/tcp_fsm.h>
#include <stdlib.h>
#include <string.h>

// Keep the PCB snapshot native and ephemeral. Only a verdict for the single
// requested local endpoint crosses into Go; no remote endpoints are inspected.
static int lg_darwin_time_wait_only(int family, const void *address, unsigned short port) {
    const char *name = "net.inet.tcp.pcblist64";
    size_t size = 0;
    if (sysctlbyname(name, NULL, &size, NULL, 0) != 0 ||
        size < 2 * sizeof(struct xinpgen) || size > 16 * 1024 * 1024) return 0;
    unsigned char *buf = malloc(size);
    if (buf == NULL) return 0;
    int accepted = 0;
    // EAGAIN here means that this read produced no usable snapshot. A second
    // complete snapshot is allowed; a positive verdict never uses partial rows.
    if (sysctlbyname(name, buf, &size, NULL, 0) != 0) {
        if (errno == ENOMEM || errno == EAGAIN) accepted = -1;
        goto done;
    }
    if (size < 2 * sizeof(struct xinpgen)) goto done;
    struct xinpgen first, last;
    memcpy(&first, buf, sizeof(first));
    memcpy(&last, buf + size - sizeof(last), sizeof(last));
    if (first.xig_len != sizeof(first) || last.xig_len != sizeof(last) ||
        (size - 2 * sizeof(first)) % sizeof(struct xtcpcb64) != 0) goto done;
    if (first.xig_gen != last.xig_gen || first.xig_sogen != last.xig_sogen ||
        first.xig_count != last.xig_count) {
        accepted = -1;
        goto done;
    }
    // XNU's count includes sockets skipped by this exported PCB view. The
    // byte framing and both generation records, not a count equality against
    // exported rows, are what let us detect a torn snapshot.
    int matched = 0;
    for (size_t offset = sizeof(first); offset < size - sizeof(last); offset += sizeof(struct xtcpcb64)) {
        struct xtcpcb64 entry;
        memcpy(&entry, buf + offset, sizeof(entry));
        if (entry.xt_len != sizeof(entry)) goto done;
        if (entry.xt_inpcb.inp_lport != htons(port)) continue;
        // Be conservative across addresses and families: a socket with this
        // local port must be an exact TIME_WAIT match, never a wildcard match,
        // bound-only socket, or any live connection.
        if (entry.t_state != TCPS_TIME_WAIT) goto done;
        if (family == AF_INET) {
            if (entry.xt_inpcb.inp_vflag != INP_IPV4 ||
                memcmp(&entry.xt_inpcb.inp_laddr, address, sizeof(struct in_addr)) != 0) goto done;
        } else if (family == AF_INET6) {
            if (entry.xt_inpcb.inp_vflag != INP_IPV6 ||
                memcmp(&entry.xt_inpcb.in6p_laddr, address, sizeof(struct in6_addr)) != 0) goto done;
        } else goto done;
        matched = 1;
    }
    accepted = matched;
done:
    free(buf);
    return accepted;
}
*/
import "C"

import (
	"errors"
	"net"
	"unsafe"

	"golang.org/x/sys/unix"
)

// Only numeric loopback addresses in explicit recovery can use the exception.
// Wildcard, hostname, and non-loopback addresses stay exclusive.
func darwinLiteralLoopback(addr string) bool {
	host, _, err := net.SplitHostPort(addr)
	return err == nil && net.ParseIP(host).IsLoopback()
}

func darwinResumeBind(family int, sa unix.Sockaddr) error {
	return darwinResumeBindWith(family, sa, darwinExclusiveBind, darwinTimeWaitOnly, darwinReuseAddrBind)
}

func darwinResumeBindWith(family int, sa unix.Sockaddr, exclusive func(int, unix.Sockaddr) error, timeWaitOnly func(int, unix.Sockaddr) bool, reusable func(int, unix.Sockaddr) error) error {
	err := exclusive(family, sa)
	if !errors.Is(err, unix.EADDRINUSE) || !timeWaitOnly(family, sa) {
		return err
	}
	return reusable(family, sa)
}

func darwinReuseAddrBind(family int, sa unix.Sockaddr) error {
	fd, err := unix.Socket(family, unix.SOCK_STREAM, unix.IPPROTO_TCP)
	if err != nil {
		return err
	}
	defer unix.Close(fd)
	unix.CloseOnExec(fd)
	if family == unix.AF_INET6 {
		if err := unix.SetsockoptInt(fd, unix.IPPROTO_IPV6, unix.IPV6_V6ONLY, 1); err != nil {
			return err
		}
	}
	// Match Go's TCP listener reuse on Darwin, without SO_REUSEPORT or listen.
	if err := unix.SetsockoptInt(fd, unix.SOL_SOCKET, unix.SO_REUSEADDR, 1); err != nil {
		return err
	}
	return unix.Bind(fd, sa)
}

func darwinTimeWaitOnly(family int, sa unix.Sockaddr) bool {
	var address unsafe.Pointer
	var port int
	switch addr := sa.(type) {
	case *unix.SockaddrInet4:
		address, port = unsafe.Pointer(&addr.Addr[0]), addr.Port
	case *unix.SockaddrInet6:
		address, port = unsafe.Pointer(&addr.Addr[0]), addr.Port
	default:
		return false
	}
	for range 3 {
		verdict := C.lg_darwin_time_wait_only(C.int(family), address, C.ushort(port))
		if verdict >= 0 {
			return verdict == 1
		}
	}
	return false
}
