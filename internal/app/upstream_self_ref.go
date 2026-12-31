package app

import (
	"errors"
	"net"
	"net/url"
	"strconv"
	"strings"
)

// validateUpstreamSelfReference rejects an upstream whose normalized
// host/port (including http/https default ports) matches the service's own
// listen socket. It is a static comparison only: no DNS or outbound calls.
func validateUpstreamSelfReference(listen string, base *url.URL) error {
	if base == nil {
		return nil
	}
	listenHost, listenPort, err := net.SplitHostPort(strings.TrimSpace(listen))
	if err != nil {
		return nil
	}
	listenNumber, err := strconv.Atoi(listenPort)
	if err != nil {
		return nil
	}
	port := base.Port()
	if port == "" {
		switch base.Scheme {
		case "http":
			port = "80"
		case "https":
			port = "443"
		default:
			return nil
		}
	}
	destinationNumber, err := strconv.Atoi(port)
	if err != nil || listenNumber != destinationNumber {
		return nil
	}
	listenTarget := parseBindTarget(canonicalMatchHost(listenHost))
	destinationTarget := parseBindTarget(canonicalMatchHost(base.Hostname()))
	if selfAddressMatch(listenTarget, destinationTarget) ||
		loopbackAliases(listen, net.JoinHostPort(base.Hostname(), port)) {
		return errors.New("上游 URL 指向本服务自身监听地址/端口（自指），请改用不同的主机或端口")
	}
	return nil
}

// selfAddressMatch keeps wildcard-derived matches narrow: a wildcard listener
// definitely covers loopback and an explicit unspecified destination, but not
// arbitrary remote numeric addresses on the same port.
func selfAddressMatch(listen, destination bindTarget) bool {
	if listen.name != "" || destination.name != "" {
		return listen.name != "" && listen.name == destination.name
	}
	if listen.isLoopback() && destination.isLoopback() {
		return true
	}
	if listen.v4Wild {
		if destination.v4Wild || (destination.v4 != nil && destination.v4.IsLoopback()) {
			return true
		}
	}
	if listen.v6Wild {
		if destination.v6Wild || (destination.v6 != nil && destination.v6.IsLoopback()) {
			return true
		}
	}
	if listen.v4 != nil {
		if destination.v4Wild || (destination.v4 != nil && listen.v4.Equal(destination.v4)) {
			return true
		}
	}
	if listen.v6 != nil {
		if destination.v6Wild || (destination.v6 != nil && listen.v6.Equal(destination.v6)) {
			return true
		}
	}
	return false
}

func canonicalMatchHost(host string) string {
	h := strings.ToLower(strings.TrimSpace(host))
	if strings.HasSuffix(h, ".") {
		h = strings.TrimSuffix(h, ".")
	}
	return h
}
