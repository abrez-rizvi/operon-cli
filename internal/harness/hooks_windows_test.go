//go:build windows

package harness

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func TestBuildHookCommandWindowsCmdC(t *testing.T) {
	tmp := t.TempDir()
	spacedDir := filepath.Join(tmp, "dir with spaces")
	if err := os.MkdirAll(spacedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	fakeBat := filepath.Join(spacedDir, "echo args.cmd")
	if err := os.WriteFile(fakeBat, []byte("@echo %*\r\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	for _, vaultArg := range []string{"", filepath.Join(tmp, "my vault")} {
		line := BuildHookCommand(fakeBat, vaultArg)
		cmd := exec.Command("cmd.exe")
		cmd.SysProcAttr = &syscall.SysProcAttr{CmdLine: "cmd.exe /c " + line}
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("cmd.exe /c %s failed: %v (%s)", line, err, string(out))
		}
		if !strings.Contains(string(out), "--hook") {
			t.Fatalf("expected --hook in output for %s, got %q", line, string(out))
		}
		if vaultArg != "" && !strings.Contains(string(out), "my vault") {
			t.Fatalf("expected vault path in output for %s, got %q", line, string(out))
		}
	}
}
