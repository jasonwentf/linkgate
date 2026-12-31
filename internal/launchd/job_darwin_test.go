//go:build darwin

package launchd

import (
	"strings"
	"testing"
)

func TestDarwinExplicitJobIdentity(t *testing.T) {
	const target = "gui/501/dev.linkgate.kernel"
	const body = target + " = {\n\tpath = /fixture/agent.plist\n\tprogram = /fixture/linkgate\n\targuments = {\n\t\t/fixture/linkgate\n\t\t-config\n\t\t/fixture/my config.yaml\n\t}\n\tenvironment = {\n\t\tLINKGATE_CONFIG => /fixture/my config.yaml\n\t}\n\tpid = 42\n}\n"
	for name, output := range map[string]string{
		"valid": body, "wrong domain": strings.Replace(body, "gui/501", "user/501", 1), "incomplete": strings.Replace(body, "\tpath = /fixture/agent.plist\n", "", 1), "duplicate": strings.Replace(body, "\tpid = 42\n", "\tpid = 42\n\tpid = 44\n", 1),
	} {
		t.Run(name, func(t *testing.T) {
			job, loaded, err := ReadJob(func(command string, args ...string) ([]byte, error) {
				if command != "/bin/launchctl" || len(args) != 2 || args[0] != "print" || args[1] != target {
					t.Fatal(command, args)
				}
				return []byte(output), nil
			}, target)
			if name == "valid" {
				if err != nil || !loaded || job.PID != 42 || len(job.Arguments) != 3 || job.Environment["LINKGATE_CONFIG"] != job.Arguments[2] {
					t.Fatalf("invalid identity: %v", err)
				}
			} else if err == nil || loaded {
				t.Fatal("invalid output accepted")
			}
		})
	}
}
