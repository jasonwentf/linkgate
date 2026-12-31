package app

import (
	"errors"
	"net/url"
	"strings"
)

const pathModeSegments = "segments"

// requestPathPolicy belongs to one configuration generation. In segments mode,
// the prefix is compiled once, splitting on literal slashes before unescaping.
type requestPathPolicy struct {
	legacyPrefix string
	segments     bool
	prefix       []string
}

func compileRequestPath(g GroupConfig) (requestPathPolicy, error) {
	prefix := strings.TrimSuffix(g.StripPrefix, "/")
	switch g.PathMode {
	case "", "legacy":
		return requestPathPolicy{legacyPrefix: prefix}, nil
	case pathModeSegments:
		policy := requestPathPolicy{segments: true}
		if prefix == "" {
			return policy, nil
		}
		if _, err := parseEscapedPath(prefix); err != nil {
			return requestPathPolicy{}, errors.New("strip_prefix 在 segments 模式下须为以 / 开头的有效 URL 路径")
		}
		for _, segment := range strings.Split(prefix[1:], "/") {
			decoded, _ := url.PathUnescape(segment) // validated above; no escape spans a slash
			policy.prefix = append(policy.prefix, decoded)
		}
		return policy, nil
	default:
		return requestPathPolicy{}, errors.New("path_mode 只支持 legacy 或 segments")
	}
}

func parseEscapedPath(path string) (*url.URL, error) {
	decoded, err := url.PathUnescape(path)
	u := &url.URL{Path: decoded, RawPath: path}
	if err != nil || !strings.HasPrefix(path, "/") || u.EscapedPath() != path {
		return nil, errors.New("须为有效 URL 路径，保留字符需使用百分号编码")
	}
	return u, nil
}

func (g *GroupConfig) upstreamBase(u UpstreamConfig) (*url.URL, error) {
	base, err := u.Base()
	if err != nil {
		return nil, err
	}
	if g.PathMode == pathModeSegments {
		if base.User != nil || base.ForceQuery || base.RawQuery != "" || strings.Contains(u.URL, "#") {
			return nil, errors.New("segments 模式的上游 url 不允许 userinfo、query 或 fragment")
		}
		// EscapedPath would otherwise normalize the whole path and could turn
		// an existing %2F into a separator (e.g. beside an unescaped space).
		if base.RawPath != "" && base.RawPath != base.EscapedPath() {
			return nil, errors.New("segments 模式的上游 url 路径须正确使用百分号编码")
		}
	}
	return base, nil
}

func (p requestPathPolicy) validateIncoming(incoming *url.URL) error {
	if !p.segments {
		return nil
	}
	// EscapedPath falls back to re-encoding when RawPath contains bytes that
	// are not valid raw-encoded path characters (for example literal non-ASCII
	// beside %2F). Refuse rather than silently dropping escaped boundaries.
	if incoming.RawPath != "" && incoming.RawPath != incoming.EscapedPath() {
		return errors.New("请求路径未按规范百分号编码")
	}
	// The outgoing request reparses its URL string; a bare # would truncate the
	// client query at a fragment boundary.
	if strings.Contains(incoming.RawQuery, "#") {
		return errors.New("请求查询串包含未编码的 #")
	}
	return nil
}

func (p requestPathPolicy) target(base, incoming *url.URL) *url.URL {
	if !p.segments {
		path := incoming.Path
		if p.legacyPrefix != "" && strings.HasPrefix(path, p.legacyPrefix) {
			path = strings.TrimPrefix(path, p.legacyPrefix)
			if path == "" {
				path = "/"
			}
		}
		return &url.URL{Scheme: base.Scheme, Host: base.Host, Path: strings.TrimSuffix(base.Path, "/") + path, RawQuery: incoming.RawQuery}
	}
	path := incoming.EscapedPath()
	if len(p.prefix) != 0 {
		path = stripPathSegments(path, p.prefix)
	}
	// Drop at most the literal separator at the join. In particular %2F is
	// not a separator. Do not clean, normalize, or deduplicate segments.
	rawPath := strings.TrimSuffix(base.EscapedPath(), "/") + path
	decoded, _ := url.PathUnescape(rawPath) // both parts are valid escaped paths
	return &url.URL{Scheme: base.Scheme, Host: base.Host, Path: decoded, RawPath: rawPath,
		RawQuery: incoming.RawQuery, ForceQuery: incoming.ForceQuery}
}

func stripPathSegments(path string, prefix []string) string {
	rest := path
	for _, want := range prefix {
		if !strings.HasPrefix(rest, "/") {
			return path
		}
		segment, tail, more := strings.Cut(rest[1:], "/")
		decoded, err := url.PathUnescape(segment)
		if err != nil || decoded != want {
			return path
		}
		rest = ""
		if more {
			rest = "/" + tail
		}
	}
	if rest == "" {
		return "/"
	}
	return rest
}

func probeRequestPath(mode, path string) (*url.URL, error) {
	if path == "" {
		path = "/health"
	}
	if !strings.HasPrefix(path, "/") {
		path = "/" + path
	}
	if mode == pathModeSegments {
		return parseEscapedPath(path)
	}
	return &url.URL{Path: path}, nil
}
