package main

import (
	"bytes"
	"encoding/json"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"operon/internal/vault"
)

func TestEndToEndCLI(t *testing.T) {
	tmp := t.TempDir()
	vaultDir := filepath.Join(tmp, "vault")
	repoDir := filepath.Join(tmp, "repo")
	t.Setenv(vault.VaultEnvVar, vaultDir)

	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitCmd := exec.Command("git", "init")
	gitCmd.Dir = repoDir
	if out, err := gitCmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v (%s)", err, string(out))
	}

	// 1. init (use D:\MAIN\operon as seed if available on this machine)
	seedArgs := []string{"init"}
	seedDir := `D:\MAIN\operon`
	hasRealSeed := false
	if fi, err := os.Stat(seedDir); err == nil && fi.IsDir() {
		seedArgs = append(seedArgs, "--seed", seedDir)
		hasRealSeed = true
	}
	var stdout, stderr bytes.Buffer
	code := run(seedArgs, nil, &stdout, &stderr)
	if code != 0 {
		t.Fatalf("init exited %d\nstdout: %s\nstderr: %s", code, stdout.String(), stderr.String())
	}
	if hasRealSeed && !strings.Contains(stdout.String(), "Seeded") {
		t.Fatalf("expected seed summary in stdout: %s", stdout.String())
	}

	// Change into repoDir for link/check/unlink.
	origWD, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(repoDir); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		_ = os.Chdir(origWD)
	})

	// 2. link
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"link"}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("link exited %d\nstdout: %s\nstderr: %s", code, stdout.String(), stderr.String())
	}

	// Verify git status is completely clean (both .operon/ and .agents/hooks.json hidden).
	statusOut, err := exec.Command("git", "status", "--porcelain").Output()
	if err != nil {
		t.Fatalf("git status failed: %v", err)
	}
	if strings.TrimSpace(string(statusOut)) != "" {
		t.Fatalf("expected clean git status after link, got:\n%s", string(statusOut))
	}

	// Verify no AGENTS.md, GEMINI.md, CONTEXT.md, or _templates/ created.
	for _, unwanted := range []string{
		"AGENTS.md",
		"GEMINI.md",
		filepath.Join(vault.RepoDirName, "CONTEXT.md"),
		filepath.Join(vault.RepoDirName, "_templates"),
		filepath.Join(vault.RepoDirName, "_active.md"),
	} {
		if _, err := os.Lstat(unwanted); !os.IsNotExist(err) {
			t.Errorf("unwanted path exists after link: %s", unwanted)
		}
	}

	// 3. Write valid + invalid docs inside .operon/project/.
	projDir := filepath.Join(repoDir, vault.RepoDirName, vault.ProjectDirName)
	valid1 := "---\ntype: decision\ntitle: First Decision\ndescription: Older valid note\nstatus: active\nupdated: 2026-10-01\n---\n"
	invalid := "---\ntype: knowledge\ntitle: Bad Note\ndescription: Missing fields\nstatus: invalid\nupdated: 2026-02-30\n---\n"
	if err := os.WriteFile(filepath.Join(projDir, "first.md"), []byte(valid1), 0o644); err != nil {
		t.Fatal(err)
	}
	badPath := filepath.Join(projDir, "bad.md")
	if err := os.WriteFile(badPath, []byte(invalid), 0o644); err != nil {
		t.Fatal(err)
	}

	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"check"}, nil, &stdout, &stderr); code != 1 {
		t.Fatalf("expected check exit 1 on invalid note, got %d (stdout=%s stderr=%s)", code, stdout.String(), stderr.String())
	}
	if !strings.Contains(stderr.String(), "project/bad.md:5:") || !strings.Contains(stderr.String(), "project/bad.md:6:") {
		t.Fatalf("expected exact line numbers in stderr, got:\n%s", stderr.String())
	}
	idxPath := filepath.Join(repoDir, vault.RepoDirName, vault.IndexFileName)
	idx, err := os.ReadFile(idxPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(idx), "First Decision") || strings.Contains(string(idx), "bad.md") {
		t.Fatalf("expected valid note indexed and bad.md quarantined:\n%s", string(idx))
	}

	// 4. check --hook (PostToolUse fast path vs .operon edit, and SessionStart)
	normalHook, _ := json.Marshal(map[string]any{
		"hookEventName": "PostToolUse",
		"cwd":           repoDir,
		"toolCall":      map[string]any{"name": "write_file", "args": map[string]any{"Path": filepath.Join(repoDir, "app.go")}},
	})
	stdout.Reset()
	if code := run([]string{"check", "--hook"}, bytes.NewReader(normalHook), &stdout, &stderr); code != 0 || strings.TrimSpace(stdout.String()) != "{}" {
		t.Fatalf("expected hook exit 0 and {}, got code=%d out=%q", code, stdout.String())
	}

	badHook, _ := json.Marshal(map[string]any{
		"hookEventName": "PostToolUse",
		"cwd":           repoDir,
		"toolCall":      map[string]any{"name": "write_file", "args": map[string]any{"Path": badPath}},
	})
	stdout.Reset()
	if code := run([]string{"check", "--hook"}, bytes.NewReader(badHook), &stdout, &stderr); code != 0 {
		t.Fatalf("expected hook exit 0 even on violation, got %d", code)
	}
	if !strings.Contains(stdout.String(), `"overwriteResult"`) || !strings.Contains(stdout.String(), "project/bad.md:5:") {
		t.Fatalf("expected overwriteResult with violation, got %q", stdout.String())
	}

	// 5. Fix invalid note -> check exits 0, newest-first order, second check preserves mtime.
	fixed := "---\ntype: knowledge\ntitle: Fixed Note\ndescription: Newer valid note\nstatus: active\nupdated: 2026-12-20T12:00:00Z\n---\n"
	if err := os.WriteFile(badPath, []byte(fixed), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"check"}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("expected check exit 0 after fix, got %d (stderr=%s)", code, stderr.String())
	}
	idx2Bytes, err := os.ReadFile(idxPath)
	if err != nil {
		t.Fatal(err)
	}
	idx2 := string(idx2Bytes)
	if posFixed, posFirst := strings.Index(idx2, "Fixed Note"), strings.Index(idx2, "First Decision"); posFixed == -1 || posFirst == -1 || posFixed > posFirst {
		t.Fatalf("expected Fixed Note before First Decision:\n%s", idx2)
	}

	oldTime := time.Date(2025, 5, 5, 5, 5, 5, 0, time.UTC)
	if err := os.Chtimes(idxPath, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"check"}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("second check exited %d: %s", code, stderr.String())
	}
	fi, err := os.Stat(idxPath)
	if err != nil {
		t.Fatal(err)
	}
	if !fi.ModTime().Equal(oldTime) {
		t.Fatalf("expected _index.md mtime %v preserved on unchanged check, got %v", oldTime, fi.ModTime())
	}

	// 6. unlink cleans repo and leaves vault intact.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"unlink"}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("unlink exited %d (stderr=%s)", code, stderr.String())
	}
	if _, err := os.Lstat(filepath.Join(repoDir, vault.RepoDirName)); !os.IsNotExist(err) {
		t.Fatal("expected .operon/ removed after unlink")
	}
	if _, err := os.Stat(filepath.Join(repoDir, ".agents", "hooks.json")); !os.IsNotExist(err) {
		t.Fatal("expected .agents/hooks.json removed after unlink")
	}
	excludeFile := filepath.Join(repoDir, ".git", "info", "exclude")
	excl, err := os.ReadFile(excludeFile)
	if err == nil && strings.Contains(string(excl), "operon") {
		t.Fatalf("expected operon entries removed from .git/info/exclude, got:\n%s", string(excl))
	}
	// Vault project notes and seeded skills must still exist.
	vaultProj := filepath.Join(vaultDir, vault.ProjectsDirName, "repo")
	for _, f := range []string{"first.md", "bad.md"} {
		if _, err := os.Stat(filepath.Join(vaultProj, f)); err != nil {
			t.Errorf("vault file %s missing after unlink: %v", f, err)
		}
	}
	if hasRealSeed {
		if _, err := os.Stat(filepath.Join(vaultDir, "skills", "grilling", "SKILL.md")); err != nil {
			t.Errorf("seeded skill missing after unlink: %v", err)
		}
	}
}
