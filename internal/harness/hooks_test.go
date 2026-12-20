package harness

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"operon/internal/vault"
)

func TestInstallAndRemoveHooksPreservesSiblings(t *testing.T) {
	repo := t.TempDir()
	agentsDir := filepath.Join(repo, ".agents")
	if err := os.MkdirAll(agentsDir, 0o755); err != nil {
		t.Fatal(err)
	}
	hooksPath := filepath.Join(agentsDir, "hooks.json")
	if err := os.WriteFile(hooksPath, []byte(`{"other":{"SessionStart":[]}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	if err := InstallHooks(repo); err != nil {
		t.Fatalf("InstallHooks failed: %v", err)
	}
	data, err := os.ReadFile(hooksPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]json.RawMessage
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if _, ok := parsed["other"]; !ok {
		t.Fatal("expected sibling hook 'other' to be preserved")
	}
	if _, ok := parsed[vault.HookKey]; !ok {
		t.Fatalf("expected hook %q to be installed", vault.HookKey)
	}
	if strings.Contains(string(data), "Stop") {
		t.Fatalf("unexpected Stop hook in hooks.json: %s", string(data))
	}

	// RemoveHooks keeps sibling hook.
	if err := RemoveHooks(repo); err != nil {
		t.Fatalf("RemoveHooks failed: %v", err)
	}
	data2, err := os.ReadFile(hooksPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed2 map[string]json.RawMessage
	if err := json.Unmarshal(data2, &parsed2); err != nil {
		t.Fatal(err)
	}
	if _, ok := parsed2[vault.HookKey]; ok {
		t.Fatal("expected operon hook to be removed")
	}
	if _, ok := parsed2["other"]; !ok {
		t.Fatal("expected sibling hook to remain")
	}

	// Install on empty repo then RemoveHooks should delete hooks.json and .agents/.
	emptyRepo := t.TempDir()
	if err := InstallHooks(emptyRepo); err != nil {
		t.Fatal(err)
	}
	if err := RemoveHooks(emptyRepo); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(emptyRepo, ".agents", "hooks.json")); !os.IsNotExist(err) {
		t.Fatal("expected empty hooks.json to be deleted")
	}
	if _, err := os.Stat(filepath.Join(emptyRepo, ".agents")); !os.IsNotExist(err) {
		t.Fatal("expected empty .agents directory to be removed")
	}
}

func TestRunHookContracts(t *testing.T) {
	tmp := t.TempDir()
	vaultDir := filepath.Join(tmp, "vault")
	repoDir := filepath.Join(tmp, "repo")
	if _, err := vault.Init(vaultDir, ""); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := vault.Link(repoDir, vaultDir, "hook-test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = vault.Unlink(repoDir) })

	// Malformed JSON fails open with {}.
	var out bytes.Buffer
	if err := RunHook(strings.NewReader("{bad"), &out); err != nil {
		t.Fatalf("expected nil error on bad JSON, got %v", err)
	}
	if strings.TrimSpace(out.String()) != "{}" {
		t.Fatalf("expected {}, got %q", out.String())
	}

	// Write an invalid file inside .operon/project/.
	badFile := filepath.Join(repoDir, vault.RepoDirName, vault.ProjectDirName, "bad.md")
	if err := os.WriteFile(badFile, []byte("# Missing frontmatter\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	// Fast path: editing a normal repo file emits {} even though bad.md exists.
	out.Reset()
	normalPayload, _ := json.Marshal(map[string]any{
		"hookEventName": "PostToolUse",
		"cwd":           repoDir,
		"toolCall": map[string]any{
			"name": "write_file",
			"args": map[string]any{"Path": filepath.Join(repoDir, "src", "main.go")},
		},
	})
	if err := RunHook(bytes.NewReader(normalPayload), &out); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "{}" {
		t.Fatalf("expected fast-path {} for non-.operon edit, got %q", out.String())
	}

	// Editing inside .operon/ via "Path" emits overwriteResult.
	out.Reset()
	badPayload, _ := json.Marshal(map[string]any{
		"hookEventName": "PostToolUse",
		"cwd":           repoDir,
		"toolCall": map[string]any{
			"name": "write_file",
			"args": map[string]any{"Path": badFile},
		},
	})
	if err := RunHook(bytes.NewReader(badPayload), &out); err != nil {
		t.Fatal(err)
	}
	var res postToolOutput
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("invalid hook JSON %q: %v", out.String(), err)
	}
	if !strings.Contains(res.OverwriteResult, "OKF validation failed:") || !strings.Contains(res.OverwriteResult, "project/bad.md:1:") {
		t.Fatalf("unexpected overwriteResult: %q", res.OverwriteResult)
	}

	// Editing inside .operon/ via "TargetFile" also triggers validation.
	out.Reset()
	targetFilePayload, _ := json.Marshal(map[string]any{
		"hookEventName": "PostToolUse",
		"cwd":           repoDir,
		"toolCall": map[string]any{
			"name": "replace_file_content",
			"args": map[string]any{"TargetFile": ".operon/project/bad.md"},
		},
	})
	if err := RunHook(bytes.NewReader(targetFilePayload), &out); err != nil {
		t.Fatal(err)
	}
	var res2 postToolOutput
	if err := json.Unmarshal(out.Bytes(), &res2); err != nil {
		t.Fatalf("invalid hook JSON %q: %v", out.String(), err)
	}
	if !strings.Contains(res2.OverwriteResult, "project/bad.md:1:") {
		t.Fatalf("expected TargetFile to trigger validation, got %q", res2.OverwriteResult)
	}

	// Editing inside .operon/ with a leading UTF-8 BOM (e.g. PowerShell pipe) still works.
	out.Reset()
	bomPayload := append([]byte{0xEF, 0xBB, 0xBF}, badPayload...)
	if err := RunHook(bytes.NewReader(bomPayload), &out); err != nil {
		t.Fatal(err)
	}
	var resBOM postToolOutput
	if err := json.Unmarshal(out.Bytes(), &resBOM); err != nil {
		t.Fatalf("invalid hook JSON for BOM input %q: %v", out.String(), err)
	}
	if !strings.Contains(resBOM.OverwriteResult, "project/bad.md:1:") {
		t.Fatalf("expected BOM-prefixed payload to trigger validation, got %q", resBOM.OverwriteResult)
	}

	// Fix bad.md -> PostToolUse emits {} and updates _index.md.
	good := "---\ntype: note\ntitle: Fixed\ndescription: Now valid\nstatus: active\nupdated: 2026-12-20\n---\n"
	if err := os.WriteFile(badFile, []byte(good), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	if err := RunHook(bytes.NewReader(badPayload), &out); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "{}" {
		t.Fatalf("expected {} after fixing note, got %q", out.String())
	}

	// SessionStart rebuilds _index.md and emits {}.
	if err := os.Remove(filepath.Join(repoDir, vault.RepoDirName, vault.IndexFileName)); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	sessPayload, _ := json.Marshal(map[string]any{
		"hookEventName": "SessionStart",
		"cwd":           repoDir,
	})
	if err := RunHook(bytes.NewReader(sessPayload), &out); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "{}" {
		t.Fatalf("expected {} from SessionStart, got %q", out.String())
	}
	idx, err := os.ReadFile(filepath.Join(repoDir, vault.RepoDirName, vault.IndexFileName))
	if err != nil || !strings.Contains(string(idx), "Fixed") {
		t.Fatalf("expected SessionStart to rebuild _index.md with Fixed, got %q (err=%v)", string(idx), err)
	}
}
