package app

import (
	"net"
	"net/url"
	"strconv"
)

// markTransferLoops marks only added routes in a newly introduced local
// cycle. A cycle entirely within accepted configuration neither blocks the
// transfer nor contributes any information to its response.
func markTransferLoops(saved, live *Config, additions []GroupConfig, addRows []int, rows []transferServicePreview) {
	if len(additions) == 0 {
		return
	}
	find := func(base *Config) [][]bool {
		groups := append(append(make([]GroupConfig, 0, len(base.Groups)+len(additions)), base.Groups...), additions...)
		byPort := make(map[int][]int, len(groups))
		for i, g := range groups {
			_, port, err := net.SplitHostPort(g.Listen)
			n, numberErr := strconv.Atoi(port)
			if err == nil && numberErr == nil {
				byPort[n] = append(byPort[n], i)
			}
		}
		out := make([][]bool, len(additions))
		newEdges := make([][][]int, len(additions))
		reverse := make([][]int, len(groups))
		for from, g := range groups {
			fresh := from - len(base.Groups)
			if fresh >= 0 {
				out[fresh] = make([]bool, len(g.Upstreams))
				newEdges[fresh] = make([][]int, len(g.Upstreams))
			}
			for line, u := range g.Upstreams {
				target, err := g.upstreamBase(u)
				if err != nil {
					continue
				}
				// Match 0.4.10's single-service guard, even for disabled lines.
				if fresh >= 0 && validateUpstreamSelfReference(g.Listen, target) != nil {
					out[fresh][line] = true
				}
				if !u.IsEnabled() {
					continue
				}
				for _, to := range byPort[transferLoopPort(target)] {
					if to == from || validateUpstreamSelfReference(groups[to].Listen, target) == nil {
						continue
					}
					reverse[to] = append(reverse[to], from)
					if fresh >= 0 {
						newEdges[fresh][line] = append(newEdges[fresh][line], to)
					}
				}
			}
		}
		for from, lines := range newEdges {
			// Walk backwards from this imported listener: any of its outbound
			// destinations that can return to it closes a new directed cycle.
			seen := make([]bool, len(groups))
			start := len(base.Groups) + from
			seen[start] = true
			queue := []int{start}
			for i := 0; i < len(queue); i++ {
				for _, next := range reverse[queue[i]] {
					if !seen[next] {
						seen[next] = true
						queue = append(queue, next)
					}
				}
			}
			for line, targets := range lines {
				for _, target := range targets {
					if seen[target] {
						out[from][line] = true
					}
				}
			}
		}
		return out
	}
	loops := find(live)
	if saved != live {
		for i, group := range find(saved) {
			for j, found := range group {
				loops[i][j] = loops[i][j] || found
			}
		}
	}
	for i, lines := range loops {
		row := &rows[addRows[i]]
		for j, found := range lines {
			if found {
				row.issue("local_forwarding_loop", row.Routes[j].RouteID)
			}
		}
	}
}

func transferLoopPort(target *url.URL) int {
	if port := target.Port(); port != "" {
		n, _ := strconv.Atoi(port)
		return n
	}
	if target.Scheme == "https" {
		return 443
	}
	return 80
}
