//go:build darwin

package main

import (
	"bytes"
	"context"
	"encoding/binary"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"linkgate/internal/app"

	"golang.org/x/sys/unix"
)

// Only -once can read a portable instance. No install, recovery, stop, or GUI
// action may inherit this identity path.
func init() {
	configureTrayOnce = func(t *tray) {
		t.prepareCandidate = func(ctx context.Context, s localSettings, prior string) (localSettings, string, func(time.Duration) *http.Client, error) {
			ops := darwinAdminOps{
				identify: func(ctx context.Context) (darwinAdminIdentity, error) {
					if id, err := productionDarwinAdminIdentity(ctx, s.configPath); err == nil {
						return id, nil
					}
					executable, err := os.Executable()
					if err != nil {
						return darwinAdminIdentity{}, err
					}
					return identifyDarwinPortableOnce(executable, s.configPath, s.adminAddr, darwinUpdateProcess, darwinPortableArgv, func(name string, args ...string) ([]byte, error) { return darwinUpdateCommand(ctx, name, args...) })
				},
				transport: darwinPeerHTTP,
			}
			return prepareDarwinCandidate(ctx, s, prior, ops)
		}
	}
}

func identifyDarwinPortableOnce(executable, config, addr string, process func(int, string) (app.UpdateProcessIdentity, error), argv func(int) ([]string, error), command func(string, ...string) ([]byte, error)) (darwinAdminIdentity, error) {
	bad := errors.New("无法核实便携内核；请从同一目录运行 linkgate 和 linkgate-tray，并用 -config 指定同一绝对路径")
	executable, err := filepath.EvalSymlinks(executable)
	if err != nil || filepath.Base(executable) != "linkgate-tray" {
		return darwinAdminIdentity{}, bad
	}
	kernel := filepath.Join(filepath.Dir(executable), "linkgate")
	if resolved, err := filepath.EvalSymlinks(kernel); err != nil || resolved != kernel {
		return darwinAdminIdentity{}, bad
	}
	config, err = filepath.Abs(config)
	if err != nil {
		return darwinAdminIdentity{}, bad
	}
	config, err = filepath.EvalSymlinks(config)
	if err != nil {
		return darwinAdminIdentity{}, bad
	}
	endpoint, err := normalizeDarwinAdmin(addr)
	if err != nil {
		return darwinAdminIdentity{}, bad
	}
	_, port, err := darwinLoopbackEndpoint("http://" + endpoint)
	if err != nil {
		return darwinAdminIdentity{}, bad
	}
	out, err := command("/usr/sbin/lsof", "-nP", "-a", "-iTCP:"+port, "-sTCP:LISTEN", "-Fpn")
	if err != nil {
		return darwinAdminIdentity{}, bad
	}
	pid := 0
	for _, line := range strings.Split(string(out), "\n") {
		if value, ok := strings.CutPrefix(line, "p"); ok {
			next, err := strconv.Atoi(value)
			if err != nil || next <= 0 || (pid != 0 && pid != next) {
				return darwinAdminIdentity{}, bad
			}
			pid = next
		}
	}
	if pid == 0 || !darwinUpdateListenerOwned(out, pid, endpoint, port) {
		return darwinAdminIdentity{}, bad
	}
	before, err := process(pid, kernel)
	if err != nil || before.PID != pid || before.Instance == "" || before.Executable != kernel {
		return darwinAdminIdentity{}, bad
	}
	args, err := argv(pid)
	if err != nil {
		return darwinAdminIdentity{}, bad
	}
	actual := ""
	switch {
	case len(args) == 3 && (args[1] == "-config" || args[1] == "--config"):
		actual = args[2]
	case len(args) == 2:
		if value, ok := strings.CutPrefix(args[1], "-config="); ok {
			actual = value
		} else {
			actual, _ = strings.CutPrefix(args[1], "--config=")
		}
	}
	if !filepath.IsAbs(actual) {
		return darwinAdminIdentity{}, bad
	}
	if actual, err := filepath.EvalSymlinks(actual); err != nil || actual != config {
		return darwinAdminIdentity{}, bad
	}
	after, err := process(pid, kernel)
	if err != nil || before != after {
		return darwinAdminIdentity{}, bad
	}
	return darwinAdminIdentity{process: before}, nil
}

func darwinPortableArgv(pid int) ([]string, error) {
	raw, err := unix.SysctlRaw("kern.procargs2", pid)
	if err != nil {
		return nil, err
	}
	return decodeDarwinPortableArgv(raw)
}

func decodeDarwinPortableArgv(raw []byte) ([]string, error) {
	bad := errors.New("无法核验便携内核启动参数")
	if len(raw) < 5 {
		return nil, bad
	}
	count := binary.LittleEndian.Uint32(raw[:4])
	if count < 1 || count > 3 {
		return nil, bad
	}
	_, raw, ok := bytes.Cut(raw[4:], []byte{0}) // exec path
	if !ok {
		return nil, bad
	}
	raw = bytes.TrimLeft(raw, "\x00") // alignment before argv[0]
	args := make([]string, 0, count)
	for i := uint32(0); i < count; i++ {
		arg, rest, ok := bytes.Cut(raw, []byte{0})
		if !ok || len(arg) == 0 {
			return nil, bad
		}
		args = append(args, string(arg))
		raw = rest
	}
	return args, nil // never interpret or retain trailing environment entries
}
