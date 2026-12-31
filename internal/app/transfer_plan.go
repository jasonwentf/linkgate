package app

import (
	"fmt"
	"net"
	"net/url"
	"strconv"
)

// Only fresh group slices are created. All previously accepted config fields
// and route trust snapshots are retained verbatim in their own generations.
func transferCandidates(saved, live *Config, groups []GroupConfig) (*Config, *Config) {
	appendGroups := func(base *Config) *Config {
		next := *base
		next.Groups = append(append(make([]GroupConfig, 0, len(base.Groups)+len(groups)), base.Groups...), groups...)
		return &next
	}
	return appendGroups(saved), appendGroups(live)
}

func planTransfer(saved, live *Config, pauses transferPauseSnapshot, draft transferDraft) (transferPreview, []GroupConfig, error) {
	if err := validateTransferFile(draft.File); err != nil {
		return transferPreview{}, nil, err
	}
	if len(draft.Choices) > len(draft.File.Services) {
		return transferPreview{}, nil, transferError(400, "invalid_transfer_choices")
	}
	services := make(map[string]transferService, len(draft.File.Services))
	for _, s := range draft.File.Services {
		services[s.ID] = s
	}
	choices := make(map[string]transferChoice, len(draft.Choices))
	for _, c := range draft.Choices {
		s, known := services[c.ServiceID]
		if _, duplicate := choices[c.ServiceID]; duplicate || !known || !validTransferChoice(s, c) {
			return transferPreview{}, nil, transferError(400, "invalid_transfer_choices")
		}
		choices[c.ServiceID] = c
	}

	// Compare against both generations: the saved admin address may only take
	// effect at restart, yet must remain free for it now. No OS checks here.
	listens := map[string]string{}
	names := map[string]bool{}
	for _, cfg := range []*Config{saved, live} {
		for _, g := range cfg.Groups {
			listens[canonicalTransferListen(g.Listen)] = "service"
			names[g.Name] = true
		}
		if !cfg.Admin.Disabled {
			listens[canonicalTransferListen(cfg.Admin.Listen)] = "admin"
		}
	}
	p := transferPreview{Services: make([]transferServicePreview, 0, len(services))}
	groups := make([]GroupConfig, 0, len(choices))
	addRows := make([]int, 0, len(choices))
	for _, s := range draft.File.Services {
		c := choices[s.ID]
		row := transferServicePreview{ServiceID: s.ID, Action: "skip", Issues: []transferIssue{},
			Warnings: []string{}, Routes: []transferRoutePreview{}}
		if c.Action == "add" {
			row.Action = "add"
			g := buildTransferGroup(live, s, c, draft.AllowOrigins, pauses, &row)
			if validTransferName(g.Name) {
				if names[g.Name] {
					row.issue("name_conflict", "")
				}
				names[g.Name] = true
			}
			if g.Listen != "" {
				if _, _, conflict := conflictingListen(listens, g.Listen); conflict {
					row.issue("port_conflict", "")
				}
				listens[g.Listen] = "addition"
			}
			addRows = append(addRows, len(p.Services))
			groups = append(groups, g)
		}
		p.Services = append(p.Services, row)
	}
	markTransferLoops(saved, live, groups, addRows, p.Services)
	p.Ready = len(groups) != 0
	for i := range p.Services {
		row := &p.Services[i]
		if len(row.Issues) != 0 {
			p.Ready = false
			// Blocked services cannot activate anything. Do not show origins as
			// effective, including when a target matches a local paused route.
			for j := range row.Routes {
				row.Routes[j].Origin, row.Routes[j].URLSource = "", ""
			}
		}
	}
	if p.Ready {
		nextSaved, nextLive := transferCandidates(saved, live, groups)
		if nextSaved.validate(false) != nil || nextLive.validate(false) != nil {
			return transferPreview{}, nil, transferError(400, "invalid_transfer_merge")
		}
	}
	return p, groups, nil
}

func canonicalTransferListen(address string) string {
	host, port, err := net.SplitHostPort(address)
	if err == nil {
		if n, err := strconv.Atoi(port); err == nil {
			return net.JoinHostPort(host, strconv.Itoa(n))
		}
	}
	return address
}

func validTransferChoice(s transferService, c transferChoice) bool {
	if c.Action == "skip" {
		return c.Name == nil && c.Port == nil && c.StripPrefix == "" && len(c.Routes) == 0
	}
	if c.Action != "add" || len(c.Routes) > len(s.Routes) {
		return false
	}
	routes := make(map[string]bool, len(s.Routes))
	for _, r := range s.Routes {
		routes[r.ID] = true
	}
	seen := make(map[string]bool, len(c.Routes))
	for _, r := range c.Routes {
		if !routes[r.RouteID] || seen[r.RouteID] {
			return false
		}
		seen[r.RouteID] = true
	}
	return true
}

func (row *transferServicePreview) issue(code, route string) {
	row.Issues = append(row.Issues, transferIssue{code, route})
}

func buildTransferGroup(cfg *Config, s transferService, c transferChoice, allowOrigins bool, pauses transferPauseSnapshot, row *transferServicePreview) GroupConfig {
	g := GroupConfig{Protocol: "http", Name: s.Name, PathMode: s.PathMode, Upstreams: make([]UpstreamConfig, 0, len(s.Routes))}
	if g.Name == "" {
		g.Name = s.ID
	}
	if c.Name != nil {
		g.Name = *c.Name
	}
	if !validTransferName(g.Name) {
		row.issue("invalid_name", "")
	} else {
		row.Name = g.Name
	}
	port := s.Port
	if c.Port != nil {
		port = *c.Port
	}
	if !validTransferPort(port) {
		code := "invalid_port"
		if c.Port == nil && port == 0 {
			code = "port_required"
		}
		row.issue(code, "")
	} else {
		row.Port = port
		g.Listen = fmt.Sprintf("127.0.0.1:%d", port)
	}
	if s.HTTP != nil {
		g.TimeoutOverrides = HTTPConfig(*s.HTTP)
	} else if s.Policy != nil {
		g.TimeoutOverrides = s.Policy.config()
	}
	needs := make(map[transferIssue]bool, len(s.Requirements))
	for _, req := range s.Requirements {
		if req.Blocking {
			row.issue(req.Code, req.RouteID)
		} else {
			needs[transferIssue{req.Code, req.RouteID}] = true
		}
	}
	if c.StripPrefix != "" {
		if !needs[transferIssue{"strip_prefix_required", ""}] || !validTransferPath(c.StripPrefix) {
			row.issue("invalid_strip_prefix", "")
		} else {
			g.StripPrefix = c.StripPrefix
		}
	} else if needs[transferIssue{"strip_prefix_required", ""}] {
		row.issue("strip_prefix_required", "")
	}

	routes := make(map[string]transferRouteChoice, len(c.Routes))
	for _, rc := range c.Routes {
		routes[rc.RouteID] = rc
	}
	enabled := false
	pinnedTimeout := false
	names := make(map[string]bool, len(s.Routes))
	for i, r := range s.Routes {
		if r.Policy != nil {
			r = r.withTemplatePolicy(i)
		}
		rc := routes[r.ID]
		u := UpstreamConfig{Kind: r.Kind, Enabled: r.Enabled, Priority: r.Priority, KeepClientHost: r.KeepClientHost,
			ConnectTimeout: r.ConnectTimeout, ResponseHeaderTimeout: r.ResponseHeaderTimeout, MaxBodyBytes: r.MaxBodyBytes,
			Probe: ProbeConfig{Type: r.Probe.Type, Method: r.Probe.Method, ExpectStatus: r.Probe.ExpectStatus,
				SuppressOnRecentSuccess: r.Probe.SuppressOnRecentSuccess}}
		if r.FailureStatuses != nil {
			u.FailureStatuses = *r.FailureStatuses
		}
		if r.Probe.TimeoutSource != "channel_default" || resolveLinePolicy(cfg, u).ProbeTimeout != r.Probe.Timeout {
			u.Probe.Timeout = r.Probe.Timeout
			pinnedTimeout = pinnedTimeout || r.Probe.TimeoutSource != "line_explicit"
		}
		u.Name = r.Name
		if u.Name == "" {
			u.Name = r.ID
		}
		if rc.Name != nil {
			u.Name = *rc.Name
		}
		if !validTransferName(u.Name) || names[u.Name] {
			row.issue("invalid_or_duplicate_route_name", r.ID)
		}
		names[u.Name] = true
		selection := transferRoutePreview{RouteID: r.ID}
		urlRequired := needs[transferIssue{"url_required", r.ID}]
		source := ""
		if rc.URL != nil {
			u.URL, source = *rc.URL, "manual"
		} else if allowOrigins && r.Origin != "" && !urlRequired {
			u.URL, source = r.Origin, "file"
		}
		if source == "" {
			row.issue("url_required", r.ID)
		} else if _, ok := parseTransferURL(u.URL); !ok {
			row.issue("invalid_url", r.ID)
			u.URL = ""
		} else if base, err := g.upstreamBase(u); err != nil {
			row.issue("invalid_url", r.ID)
			u.URL = ""
		} else if path := base.EscapedPath(); r.Origin != "" && urlRequired && (path == "" || path == "/") {
			// Only a personal file can carry an origin. With one present, the
			// URL requirement means the export omitted a non-root base path.
			row.issue("url_required", r.ID)
			u.URL = ""
		} else {
			selection.Origin = (&url.URL{Scheme: base.Scheme, Host: base.Host}).String()
			selection.URLSource = source
		}
		row.Routes = append(row.Routes, selection)
		if r.Probe.Type == "http" {
			u.Probe.Path = "/health" // fixed built-in, not the destination's path
			if rc.ProbePath != "" {
				if !needs[transferIssue{"probe_path_required", r.ID}] || !validTransferPath(rc.ProbePath) {
					row.issue("invalid_probe_path", r.ID)
				} else {
					u.Probe.Path = rc.ProbePath
				}
			} else if needs[transferIssue{"probe_path_required", r.ID}] {
				row.issue("probe_path_required", r.ID)
			}
			// 0 means 'inherit' in runtime YAML, so a nonzero destination
			// global cannot express the source's default 200–399 semantics.
			if p, _ := effectiveProbe(cfg, u); p.ExpectStatus != r.Probe.ExpectStatus {
				row.issue("probe_expect_status_conflict", r.ID)
			}
		} else if rc.ProbePath != "" {
			row.issue("invalid_probe_path", r.ID)
		}
		if u.IsEnabled() && pauses.paused(u) {
			row.issue("paused_target_conflict", r.ID)
		}
		enabled = enabled || u.IsEnabled()
		g.Upstreams = append(g.Upstreams, u)
	}
	row.Warnings = append(row.Warnings, "will_listen_loopback", "inherits_destination_globals", "os_port_unchecked")
	if !enabled {
		row.issue("no_enabled_routes", "")
	} else if cfg.Health.Enabled {
		row.Warnings = append(row.Warnings, "automatic_probes_after_apply")
	}
	if pinnedTimeout {
		row.Warnings = append(row.Warnings, "probe_timeout_pinned")
	}
	return g
}
