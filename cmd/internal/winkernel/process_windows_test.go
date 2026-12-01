//go:build windows

package winkernel

import (
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestMain(m *testing.M) {
	if os.Getenv("LINKGATE_WINKERNEL_TEST_CHILD") == "1" {
		// Command passes kernel flags, so don't let the test runner parse them.
		time.Sleep(30 * time.Second)
		os.Exit(0)
	}
	os.Exit(m.Run())
}

func TestStopChildRecordedByNonTrayParent(t *testing.T) {
	kernel, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	t.Setenv("LOCALAPPDATA", t.TempDir())
	config := filepath.Join(t.TempDir(), "config with spaces.yaml")
	cmd := Command(kernel, config)
	if cmd.SysProcAttr.CreationFlags != windows.CREATE_NO_WINDOW || cmd.Dir != filepath.Dir(kernel) ||
		!slices.Equal(cmd.Args, []string{kernel, "-config", config}) || cmd.Stdout != nil || cmd.Stderr != nil {
		t.Fatal("kernel must be launched with only CREATE_NO_WINDOW and without installer output pipes")
	}
	cmd.Env = append(os.Environ(), "LINKGATE_WINKERNEL_TEST_CHILD=1")
	if err := cmd.Start(); err != nil {
		t.Fatal(err)
	}
	defer func() {
		_ = cmd.Process.Kill()
		_ = cmd.Wait()
	}()
	if err := Remember(kernel, config, uint32(cmd.Process.Pid)); err != nil {
		t.Fatal(err)
	}
	if stopped, err := StopRemembered(kernel, config+".other"); err != nil || stopped {
		t.Fatalf("different config must not own the child: stopped=%t, err=%v", stopped, err)
	}
	if stopped, err := StopRemembered(kernel, config); err != nil || !stopped {
		t.Fatalf("cannot stop the child by persisted identity: stopped=%t, err=%v", stopped, err)
	}
}
