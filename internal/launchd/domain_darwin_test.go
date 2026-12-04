//go:build darwin

package launchd

import (
	"errors"
	"strings"
	"testing"
)

func TestCheckGUI(t *testing.T) {
	for _, tc := range []struct {
		name                    string
		uid, euid               int
		managerUID, managerName string
		failure                 string
		allowed                 bool
	}{
		{"aqua", 501, 501, "501\n", "Aqua\n", "", true},
		{"root", 0, 0, "0", "Aqua", "", false},
		{"effective-root", 501, 0, "501", "Aqua", "", false},
		{"switched-user", 501, 502, "501", "Aqua", "", false},
		{"foreign-manager", 501, 501, "502", "Aqua", "", false},
		{"invalid-manager", 501, 501, "not-a-uid", "Aqua", "", false},
		{"ssh", 501, 501, "501", "Background", "", false},
		{"user-domain", 501, 501, "501", "StandardIO", "", false},
		{"uid-query-error", 501, 501, "501", "Aqua", "manageruid", false},
		{"name-query-error", 501, 501, "501", "Aqua", "managername", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			calls := 0
			err := checkGUI(func(name string, args ...string) ([]byte, error) {
				calls++
				if name != "/bin/launchctl" || len(args) != 1 {
					t.Fatal("unexpected command")
				}
				if args[0] == tc.failure {
					return nil, errors.New("query denied")
				}
				switch args[0] {
				case "manageruid":
					return []byte(tc.managerUID), nil
				case "managername":
					return []byte(tc.managerName), nil
				default:
					t.Fatal("unexpected operation")
					return nil, nil
				}
			}, tc.uid, tc.euid)
			if (err == nil) != tc.allowed {
				t.Fatalf("allowed=%v error=%v", tc.allowed, err)
			}
			if err != nil && !strings.Contains(err.Error(), "launchd 域不匹配") {
				t.Fatal(err)
			}
			if (tc.uid == 0 || tc.euid == 0 || tc.uid != tc.euid) && calls != 0 {
				t.Fatal("queried launchd for unsupported identity")
			}
		})
	}
}
