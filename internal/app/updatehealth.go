package app

import (
	"context"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/url"
	"path/filepath"
	"time"
)

const (
	UpdateHealthBudget    = 30 * time.Second
	UpdateHealthSuccesses = 3
)

type UpdateHealthExpectation struct {
	Version      string
	ConfigPath   string
	ConfigSHA256 string
	Process      UpdateProcessIdentity
	Components   []UpdateComponentState
}

type UpdateHealthObservation struct {
	Authenticated bool
	Version       string
	ConfigPath    string
	ConfigSHA256  string
	Process       UpdateProcessIdentity
	Components    []UpdateComponentState
}

// A probe must authenticate with the ORIGINAL token and identify the process
// owning the admin socket. NewUpdateAdminHealthProbe handles the HTTP half;
// platform code supplies local process/config/component inspection.
type UpdateHealthProbe func(context.Context) (UpdateHealthObservation, error)

type UpdateLocalHealthInspector func(context.Context) (UpdateHealthObservation, error)

func NewUpdateAdminHealthProbe(baseURL, originalToken string, inspect UpdateLocalHealthInspector) (UpdateHealthProbe, error) {
	u, err := url.Parse(baseURL)
	if err != nil || u.Scheme != "http" || u.User != nil || u.RawQuery != "" || u.Fragment != "" ||
		(u.Path != "" && u.Path != "/") || u.Port() == "" || originalToken == "" || inspect == nil {
		return nil, updateFailure("health_endpoint")
	}
	ip := net.ParseIP(u.Hostname())
	if ip == nil || !ip.IsLoopback() {
		return nil, updateFailure("health_endpoint")
	}
	u.Path = "/__linkgate/v1/status"
	endpoint := u.String()
	client := &http.Client{
		Timeout:       2 * time.Second,
		Transport:     &http.Transport{Proxy: nil, DisableKeepAlives: true, ResponseHeaderTimeout: 2 * time.Second},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return func(ctx context.Context) (UpdateHealthObservation, error) {
		request, err := http.NewRequestWithContext(ctx, http.MethodGet, endpoint, nil)
		if err != nil {
			return UpdateHealthObservation{}, updateFailure("health")
		}
		request.Header.Set("X-Linkgate-Token", originalToken)
		response, err := client.Do(request)
		if err != nil {
			return UpdateHealthObservation{}, updateFailure("health")
		}
		defer response.Body.Close()
		if response.StatusCode != http.StatusOK {
			return UpdateHealthObservation{}, updateFailure("health_auth")
		}
		var status struct {
			Version    string `json:"version"`
			ConfigPath string `json:"config_path"`
		}
		data, err := io.ReadAll(io.LimitReader(response.Body, updateMaxMetadataSize+1))
		if err != nil || int64(len(data)) > updateMaxMetadataSize || json.Unmarshal(data, &status) != nil {
			return UpdateHealthObservation{}, updateFailure("health")
		}
		observation, err := inspect(ctx)
		if err != nil {
			return UpdateHealthObservation{}, updateFailure("health_ownership")
		}
		observation.Authenticated, observation.Version, observation.ConfigPath = true, status.Version, status.ConfigPath
		return observation, nil
	}, nil
}

func matchUpdateHealthBaseline(journal UpdateJournal, expected UpdateHealthExpectation) error {
	baseline := journal.Baseline
	if baseline == nil || expected.Version != journal.Verified.Candidate.Version || expected.ConfigPath != baseline.ConfigPath ||
		expected.ConfigSHA256 != baseline.ConfigSHA256 || expected.Process.Owner != baseline.Process.Owner ||
		expected.Process.Executable != baseline.Process.Executable || expected.Process.Instance == baseline.Process.Instance ||
		!sameUpdateComponents(expected.Components, baseline.Components) {
		return updateFailure("health_baseline")
	}
	return nil
}

func sameUpdateComponents(a, b []UpdateComponentState) bool {
	if len(a) != len(b) || len(a) == 0 {
		return false
	}
	states := make(map[string]bool)
	for _, component := range a {
		if _, duplicate := states[component.Name]; duplicate || component.Name == "" {
			return false
		}
		states[component.Name] = component.Running
	}
	seen := make(map[string]bool)
	for _, component := range b {
		running, found := states[component.Name]
		if !found || seen[component.Name] || running != component.Running {
			return false
		}
		seen[component.Name] = true
	}
	return true
}

func updateHealthMatches(expected UpdateHealthExpectation, observation UpdateHealthObservation) bool {
	return observation.Authenticated && observation.Version == expected.Version &&
		observation.ConfigPath == expected.ConfigPath && observation.ConfigSHA256 == expected.ConfigSHA256 &&
		observation.Process == expected.Process && sameUpdateComponents(expected.Components, observation.Components)
}

// CheckUpdateHealth requires three consecutive authenticated, owned, config-
// preserving observations within a 30 second total budget. Failure never commits.
func CheckUpdateHealth(ctx context.Context, expected UpdateHealthExpectation, probe UpdateHealthProbe) error {
	return checkUpdateHealth(ctx, expected, probe, time.Second)
}

func checkUpdateHealth(ctx context.Context, expected UpdateHealthExpectation, probe UpdateHealthProbe, interval time.Duration) error {
	if probe == nil || updateStableVersion.FindStringSubmatch(expected.Version) == nil ||
		!validUpdateProcess(expected.Process) || !filepath.IsAbs(expected.ConfigPath) ||
		!validUpdateDigest(expected.ConfigSHA256) || !sameUpdateComponents(expected.Components, expected.Components) {
		return updateFailure("health_expectation")
	}
	ctx, cancel := context.WithTimeout(ctx, UpdateHealthBudget)
	defer cancel()
	consecutive := 0
	for {
		if ctx.Err() != nil {
			return updateFailure("health_timeout")
		}
		attempt, cancel := context.WithTimeout(ctx, 2*time.Second)
		observation, err := probe(attempt)
		attemptExpired := attempt.Err() != nil
		cancel()
		if ctx.Err() != nil {
			return updateFailure("health_timeout")
		}
		if err == nil && !attemptExpired && updateHealthMatches(expected, observation) {
			consecutive++
			if consecutive == UpdateHealthSuccesses {
				return nil
			}
		} else {
			consecutive = 0
		}
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return updateFailure("health_timeout")
		case <-timer.C:
		}
	}
}
