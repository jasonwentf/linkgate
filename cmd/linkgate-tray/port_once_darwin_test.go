//go:build darwin

package main

import (
	"errors"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"golang.org/x/sys/unix"
	"linkgate/internal/app"
)

func TestDarwinVacancyRequiresSuccessfulBind(t *testing.T) {
	for _, err := range []error{nil, unix.EADDRINUSE, unix.ECONNREFUSED, unix.EACCES} {
		called := 0
		blocked := darwinPortUnavailableWith("localhost:18766", func(family int, sa unix.Sockaddr) error {
			called++
			switch addr := sa.(type) {
			case *unix.SockaddrInet4:
				if family != unix.AF_INET || addr.Port != 18766 || addr.Addr != [4]byte{127, 0, 0, 1} {
					t.Fatal(sa)
				}
			case *unix.SockaddrInet6:
				if family != unix.AF_INET6 || addr.Port != 18766 || addr.Addr[15] != 1 {
					t.Fatal(sa)
				}
			default:
				t.Fatal(sa)
			}
			return err
		})
		if blocked != (err != nil) || err == nil && called != 2 {
			t.Fatal(err, blocked, called)
		}
	}
	if !darwinPortUnavailableWith("192.0.2.10:18766", func(int, unix.Sockaddr) error { t.Fatal("non-loopback destination probed"); return nil }) {
		t.Fatal("accepted non-loopback")
	}
}

func TestDarwinBootstrapChecksSavedAndActivePortsWithoutClient(t *testing.T) {
	f := newDarwinBootstrapFixture(t, false)
	f.tray.settings.adminAddr = "127.0.0.1:18766"
	f.tray.settings.adminListen = "127.0.0.1:18766"
	f.tray.activeSettings.adminAddr = "127.0.0.1:18767"
	f.tray.cli = nil // production check does not depend on HTTP, authentication or a pinned generation
	var ports []string
	f.ops.portUnavailable = func(addr string) bool { ports = append(ports, addr); return addr == "127.0.0.1:18767" }
	if f.tray.bootstrapPortUnavailable(f.ops.portUnavailable) != true || !reflect.DeepEqual(ports, []string{"127.0.0.1:18766", "127.0.0.1:18767"}) {
		t.Fatal(ports)
	}
}

func TestDarwinPortableOnceRequiresSameProcessAndConfig(t *testing.T) {
	dir, _ := filepath.EvalSymlinks(t.TempDir())
	tray, kernel, config := filepath.Join(dir, "linkgate-tray"), filepath.Join(dir, "linkgate"), filepath.Join(dir, "my config.yaml")
	for _, path := range []string{tray, kernel, config} {
		if err := os.WriteFile(path, []byte("fixture"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	for _, scenario := range []string{"explicit", "equals", "different config", "different binary", "pid reuse", "ambiguous", "no process arguments"} {
		t.Run(scenario, func(t *testing.T) {
			count := 0
			id, err := identifyDarwinPortableOnce(tray, config, "localhost:18766", func(pid int, path string) (app.UpdateProcessIdentity, error) {
				count++
				if pid != 42 || path != kernel {
					t.Fatalf("bad process lookup %d %s", pid, path)
				}
				if scenario == "different binary" {
					path += ".foreign"
				}
				gen := "same"
				if scenario == "pid reuse" && count == 2 {
					gen = "other"
				}
				return app.UpdateProcessIdentity{PID: pid, Executable: path, Instance: gen}, nil
			}, func(pid int) ([]string, error) {
				switch scenario {
				case "equals":
					return []string{kernel, "-config=" + config}, nil
				case "different config":
					return []string{kernel, "-config", config + ".other"}, nil
				case "no process arguments":
					return nil, errors.New("unavailable")
				}
				return []string{kernel, "-config", config}, nil
			}, func(name string, args ...string) ([]byte, error) {
				if name != "/usr/sbin/lsof" || !reflect.DeepEqual(args, []string{"-nP", "-a", "-iTCP:18766", "-sTCP:LISTEN", "-Fpn"}) {
					t.Fatal(name, args)
				}
				output := "p42\nn127.0.0.1:18766\n"
				if scenario == "ambiguous" {
					output += "p93\nn*:18766\n"
				}
				return []byte(output), nil
			})
			if scenario == "explicit" || scenario == "equals" {
				if err != nil || count != 2 || id.process.PID != 42 {
					t.Fatal(err, count)
				}
			} else if err == nil {
				t.Fatal("unverified process allowed")
			}
		})
	}
}

func TestDarwinPortableArgvDoesNotReturnEnvironment(t *testing.T) {
	raw := append([]byte{3, 0, 0, 0}, []byte("/dir/linkgate\x00\x00\x00linkgate\x00-config\x00/dir/config file.yaml\x00LINKGATE_TOKEN=fixture\x00")...)
	if got, err := decodeDarwinPortableArgv(raw); err != nil || !reflect.DeepEqual(got, []string{"linkgate", "-config", "/dir/config file.yaml"}) {
		t.Fatal(got, err)
	}
	if _, err := decodeDarwinPortableArgv(raw[:22]); err == nil {
		t.Fatal("accepted truncated argv")
	}
}
