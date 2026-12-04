//go:build darwin

package main

import (
	"errors"
	"os"
	"strconv"
	"strings"
	"testing"
)

func TestDarwinQueryRejectsWrongDomainBeforeList(t *testing.T) {
	for _, manager := range []string{"foreign", "Background", "query-error"} {
		t.Run(manager, func(t *testing.T) {
			listed := false
			_, loaded, err := queryDarwinAgent("test", func(_ string, args ...string) ([]byte, error) {
				switch args[0] {
				case "manageruid":
					if manager == "query-error" {
						return nil, errors.New("query denied")
					}
					uid := os.Getuid()
					if manager == "foreign" {
						uid++
					}
					return []byte(strconv.Itoa(uid)), nil
				case "managername":
					return []byte(manager), nil
				default:
					listed = true
					return nil, nil
				}
			})
			if err == nil || loaded || listed || !strings.Contains(err.Error(), "launchd 域不匹配") {
				t.Fatalf("loaded=%v listed=%v error=%v", loaded, listed, err)
			}
		})
	}
}

func TestDarwinDomainErrorNeverChangesInstall(t *testing.T) {
	for _, uninstall := range []bool{false, true} {
		f := newDarwinInstallFixture(t, true)
		before, _ := os.ReadFile(f.plist)
		f.ops.query = func(label string) (darwinAgentIdentity, bool, error) {
			return queryDarwinAgent(label, func(string, ...string) ([]byte, error) { return []byte("invalid domain"), nil })
		}
		if err := f.install(uninstall); err == nil || !strings.Contains(err.Error(), "launchd 域不匹配") {
			t.Fatal(err)
		}
		after, _ := os.ReadFile(f.plist)
		marker, _ := os.ReadFile(f.state)
		if len(f.calls) != 0 || string(before) != string(after) || string(marker) != "installed\n" || !f.loaded {
			t.Fatal("domain error changed installation")
		}
	}
}
