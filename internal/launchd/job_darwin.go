//go:build darwin

package launchd

import (
	"errors"
	"fmt"
	"os/exec"
	"strconv"
	"strings"
)

// Job describes the registration returned by print for an explicit GUI target.
// Do not include command output in errors: the environment can contain secrets.
type Job struct {
	Path, Program string
	Arguments     []string
	Environment   map[string]string
	PID           int
}

// ReadJob requires the caller to have checked CheckGUI. Absence is distinct
// from query or parse failure; a partial identity never grants ownership.
func ReadJob(command Command, target string) (Job, bool, error) {
	out, err := command("/bin/launchctl", "print", target)
	var exit *exec.ExitError
	if errors.As(err, &exit) && (exit.ExitCode() == 3 || exit.ExitCode() == 113) {
		return Job{}, false, nil
	}
	if err != nil {
		return Job{}, false, fmt.Errorf("无法查询当前用户的 LaunchAgent: %w", err)
	}
	job := Job{Environment: make(map[string]string)}
	bad := errors.New("无法核验运行中的 LaunchAgent")
	var section string
	seen := make(map[string]bool)
	for i, line := range strings.Split(string(out), "\n") {
		if i == 0 && line != target+" = {" {
			return Job{}, false, bad
		}
		if value, ok := strings.CutPrefix(line, "\t\t"); ok {
			switch section {
			case "arguments":
				job.Arguments = append(job.Arguments, value)
			case "environment", "inherited environment", "default environment":
				key, value, ok := strings.Cut(value, " => ")
				if !ok {
					return Job{}, false, bad
				}
				switch key {
				case "HOME", "LINKGATE_CONFIG", "LINKGATE_TOKEN", "LINKGATE_ADMIN":
				default:
					continue
				}
				if prior, exists := job.Environment[key]; exists && prior != value {
					return Job{}, false, bad
				}
				job.Environment[key] = value
			}
			continue
		}
		section = ""
		key, value, ok := strings.Cut(strings.TrimPrefix(line, "\t"), " = ")
		if !ok || !strings.HasPrefix(line, "\t") {
			continue
		}
		switch key {
		case "path", "program", "pid", "arguments", "environment", "inherited environment", "default environment":
			if seen[key] {
				return Job{}, false, bad
			}
			seen[key] = true
			switch key {
			case "path":
				job.Path = value
			case "program":
				job.Program = value
			case "pid":
				job.PID, err = strconv.Atoi(value)
				if err != nil || job.PID <= 0 {
					return Job{}, false, bad
				}
			default:
				if value != "{" {
					return Job{}, false, bad
				}
				section = key
			}
		}
	}
	if job.Path == "" || job.Program == "" || len(job.Arguments) == 0 {
		return Job{}, false, bad
	}
	return job, true, nil
}
