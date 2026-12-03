package app

import (
	"context"
	"errors"
	"net"
	"net/url"
	"regexp"
	"runtime"
	"strings"
	"syscall"
)

// urlInText 捕获错误文案里出现的 URL。覆盖面比 http(s) 更宽：
//   - 任意 scheme（ftp、socks5、redis…）；
//   - 无 scheme 的协议相对形式 //user:pass@host。
//
// 引号、反引号不作为结束符：秘密里可能就含引号（如 http://user:p'ass@host），
// 在引号处截断会把剩余秘密留在文案里。结束符只认空白与尖括号，末尾的标点
// 与引号在解析前统一剥离。
var urlInText = regexp.MustCompile(`(?i)[a-z][a-z0-9+.\-]*://[^\s<>]+|//[^\s<>]+`)

const redactedURL = "<redacted-url>"

// redactURLText 把文本里每个 URL 压成 scheme://host（协议相对形式保留 //host）。
//
// 上游 URL 可能带 user:password@ 或 ?token= 这类秘密，而 net/http、url.Parse
// 的错误文案经常原样回显整条 URL。对外返回的 4xx/5xx、事件与日志统一走这里，
// 只保留 scheme 与 host:port，去掉 userinfo、path、query 和 fragment。
// 解析失败时宁可直接整体替换成 <redacted-url>，不保留原文。
func redactURLText(s string) string {
	if s == "" || !strings.Contains(s, "/") {
		return s
	}
	return urlInText.ReplaceAllStringFunc(s, func(raw string) string {
		trimmed := strings.TrimRight(raw, ".,;:!?)]}\"'`")
		suffix := raw[len(trimmed):]
		u, err := url.Parse(trimmed)
		if err != nil || u.Host == "" {
			return redactedURL + suffix
		}
		if u.Scheme == "" {
			return "//" + u.Host + suffix
		}
		return u.Scheme + "://" + u.Host + suffix
	})
}

func formatUpstreamError(err error, reason string) string {
	if err == nil {
		return "unknown"
	}
	if reason != "" {
		return certificateErrorSummary(reason)
	}
	if summary := networkErrorSummary(err); summary != "" {
		return summary
	}
	return redactURLText(err.Error())
}

// Network errors can expose addresses even when there is no URL to redact.
// Never render a DNS or socket error's free-form text, including wrapped text.
func networkErrorSummary(err error) string {
	var dns *net.DNSError
	if errors.As(err, &dns) {
		switch {
		case dns.Timeout() || errors.Is(err, context.DeadlineExceeded):
			return "DNS lookup failed: i/o timeout"
		case errors.Is(err, context.Canceled):
			return "DNS lookup canceled"
		case dns.IsNotFound:
			return "DNS lookup failed: no such host"
		default:
			return "DNS lookup failed"
		}
	}
	var op *net.OpError
	if errors.As(err, &op) {
		// On Windows the socket errno is a WinSock value, not the POSIX value.
		const (
			wsaConnectionRefused  syscall.Errno = 10061
			wsaConnectionReset    syscall.Errno = 10054
			wsaTimedOut           syscall.Errno = 10060
			wsaHostUnreachable    syscall.Errno = 10065
			wsaNetworkUnreachable syscall.Errno = 10051
		)
		switch {
		case socketErrorIs(err, syscall.ECONNREFUSED, wsaConnectionRefused):
			return "connection refused"
		case socketErrorIs(err, syscall.ECONNRESET, wsaConnectionReset):
			return "connection reset"
		case errors.Is(err, syscall.EPIPE):
			return "broken pipe"
		case op.Timeout() || errors.Is(err, context.DeadlineExceeded) || socketErrorIs(err, syscall.ETIMEDOUT, wsaTimedOut):
			return "i/o timeout"
		case errors.Is(err, context.Canceled):
			return "context canceled"
		case socketErrorIs(err, syscall.EHOSTUNREACH, wsaHostUnreachable):
			return "host unreachable"
		case socketErrorIs(err, syscall.ENETUNREACH, wsaNetworkUnreachable):
			return "network unreachable"
		}
		switch op.Op {
		case "dial":
			return "connection failed"
		case "read":
			return "network read failed"
		case "write":
			return "network write failed"
		default:
			return "network operation failed"
		}
	}
	var addr *net.AddrError
	var invalidAddr net.InvalidAddrError
	if errors.As(err, &addr) || errors.As(err, &invalidAddr) {
		return "invalid network address"
	}
	return ""
}

func socketErrorIs(err error, posix, winsock syscall.Errno) bool {
	return errors.Is(err, posix) || (runtime.GOOS == "windows" && errors.Is(err, winsock))
}
