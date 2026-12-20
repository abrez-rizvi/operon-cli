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

	"github.com/abrez-rizvi/operon-cli/internal/okf"
	"github.com/abrez-rizvi/operon-cli/internal/vault"
)

func TestEndToEndAgentOperatorFlow(t *testing.T) {
	tmp := t.TempDir()
	vaultDir := filepath.Join(tmp, "vault")
	repoDir := filepath.Join(tmp, "repo")
	hooksFile := filepath.Join(tmp, "hooks.json")

	t.Setenv(vault.VaultEnvVar, vaultDir)
	t.Setenv(vault.HooksEnvVar, hooksFile)

	// Seed an existing sibling hook to verify init preserves it.
	if err := os.WriteFile(hooksFile, []byte(`{"orca-status":{"PreInvocation":[]}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	// 1. init creates vault and installs global hooks with absolute binary path.
	var stdout, stderr bytes.Buffer
	if code := run([]string{"init"}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("init exited %d\nstdout: %s\nstderr: %s", code, stdout.String(), stderr.String())
	}
	for _, want := range []string{"binary:", "vault:", "hooks:", "index:"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("expected %q in init output:\n%s", want, stdout.String())
		}
	}
	hooksData, err := os.ReadFile(hooksFile)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(hooksData), "orca-status") || !strings.Contains(string(hooksData), `"operon"`) {
		t.Fatalf("expected both orca-status and operon in hooks.json:\n%s", string(hooksData))
	}

	// 2. Agent imports a skill directly into <vault>/skills/demo/SKILL.md.
	skillPath := filepath.Join(vaultDir, "skills", "demo", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(skillPath), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(skillPath, []byte("---\ntype: skill\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	vaultHook, _ := json.Marshal(map[string]any{
		"hookEventName": "PostToolUse",
		"cwd":           tmp,
		"toolCall":      map[string]any{"name": "write_file", "args": map[string]any{"Path": skillPath}},
	})
	stdout.Reset()
	if code := run([]string{"check", "--hook"}, bytes.NewReader(vaultHook), &stdout, &stderr); code != 0 {
		t.Fatalf("expected hook exit 0, got %d", code)
	}
	if !strings.Contains(stdout.String(), "skills/demo/SKILL.md:1:") || !strings.Contains(stdout.String(), "Required frontmatter:") {
		t.Fatalf("expected vault PostToolUse error + SchemaHint, got %q", stdout.String())
	}

	// Fix imported skill and verify `check --vault` exits 0.
	validSkill := "---\ntype: skill\ntitle: Demo Skill\ndescription: Imported by agent\nstatus: active\nupdated: 2026-12-01\n---\n"
	if err := os.WriteFile(skillPath, []byte(validSkill), 0o644); err != nil {
		t.Fatal(err)
	}
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"check", "--vault", vaultDir}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("check --vault exited %d (stderr=%s)", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "OK: 1 valid doc(s)") {
		t.Fatalf("unexpected check --vault output: %s", stdout.String())
	}

	// 3. Create a git repo and verify SessionStart before link tells agent to link.
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	gitCmd := exec.Command("git", "init")
	gitCmd.Dir = repoDir
	if out, err := gitCmd.CombinedOutput(); err != nil {
		t.Fatalf("git init failed: %v (%s)", err, string(out))
	}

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

	sessBefore, _ := json.Marshal(map[string]any{"hookEventName": "SessionStart", "cwd": repoDir})
	stdout.Reset()
	if code := run([]string{"check", "--hook"}, bytes.NewReader(sessBefore), &stdout, &stderr); code != 0 {
		t.Fatalf("SessionStart before link exited %d", code)
	}
	if !strings.Contains(stdout.String(), `"injectSteps"`) || !strings.Contains(stdout.String(), "link") {
		t.Fatalf("expected SessionStart before link to suggest link, got %q", stdout.String())
	}

	// 4. link mounts .operon/, leaves git status clean, and creates NO .agents/hooks.json.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"link"}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("link exited %d\nstdout: %s\nstderr: %s", code, stdout.String(), stderr.String())
	}
	for _, want := range []string{"repo:", "slug:", "project:", "global:", "index:"} {
		if !strings.Contains(stdout.String(), want) {
			t.Fatalf("expected %q in link output:\n%s", want, stdout.String())
		}
	}
	statusOut, err := exec.Command("git", "status", "--porcelain").Output()
	if err != nil {
		t.Fatalf("git status failed: %v", err)
	}
	if strings.TrimSpace(string(statusOut)) != "" {
		t.Fatalf("expected clean git status after link, got:\n%s", string(statusOut))
	}
	for _, unwanted := range []string{
		"AGENTS.md",
		"GEMINI.md",
		filepath.Join(".agents", "hooks.json"),
		filepath.Join(vault.RepoDirName, "CONTEXT.md"),
		filepath.Join(vault.RepoDirName, "_templates"),
		filepath.Join(vault.RepoDirName, "_active.md"),
	} {
		if _, err := os.Lstat(unwanted); !os.IsNotExist(err) {
			t.Errorf("unwanted path exists after link: %s", unwanted)
		}
	}

	// 5. SessionStart after link refreshes _index.md and injects instructions.
	idxPath := filepath.Join(repoDir, vault.RepoDirName, vault.IndexFileName)
	_ = os.Remove(idxPath)
	stdout.Reset()
	if code := run([]string{"check", "--hook"}, bytes.NewReader(sessBefore), &stdout, &stderr); code != 0 {
		t.Fatalf("SessionStart after link exited %d", code)
	}
	if !strings.Contains(stdout.String(), ".operon/_index.md") || !strings.Contains(stdout.String(), okf.SchemaHint) {
		t.Fatalf("unexpected SessionStart after link output: %q", stdout.String())
	}

	// 6. Write valid + invalid docs inside .operon/project/.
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
	if !strings.Contains(stderr.String(), "project/bad.md:5:") ||
		!strings.Contains(stderr.String(), "project/bad.md:6:") ||
		!strings.Contains(stderr.String(), okf.SchemaHint) {
		t.Fatalf("expected exact line numbers + SchemaHint in stderr, got:\n%s", stderr.String())
	}
	idx, err := os.ReadFile(idxPath)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(string(idx), "First Decision") || strings.Contains(string(idx), "bad.md") {
		t.Fatalf("expected valid note indexed and bad.md quarantined:\n%s", string(idx))
	}

	// PostToolUse fast path vs .operon edit.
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

	// Fix invalid note -> check exits 0, newest-first order, second check preserves mtime.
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

	// 7. unlink cleans repo and leaves vault intact.
	stdout.Reset()
	stderr.Reset()
	if code := run([]string{"unlink"}, nil, &stdout, &stderr); code != 0 {
		t.Fatalf("unlink exited %d (stderr=%s)", code, stderr.String())
	}
	if _, err := os.Lstat(filepath.Join(repoDir, vault.RepoDirName)); !os.IsNotExist(err) {
		t.Fatal("expected .operon/ removed after unlink")
	}
	excludeFile := filepath.Join(repoDir, ".git", "info", "exclude")
	excl, err := os.ReadFile(excludeFile)
	if err == nil && strings.Contains(string(excl), "operon") {
		t.Fatalf("expected operon entries removed from .git/info/exclude, got:\n%s", string(excl))
	}
	vaultProj := filepath.Join(vaultDir, vault.ProjectsDirName, "repo")
	for _, f := range []string{"first.md", "bad.md"} {
		if _, err := os.Stat(filepath.Join(vaultProj, f)); err != nil {
			t.Errorf("vault file %s missing after unlink: %v", f, err)
		}
	}
	if _, err := os.Stat(skillPath); err != nil {
		t.Errorf("vault skill missing after unlink: %v", err)
	}
}
