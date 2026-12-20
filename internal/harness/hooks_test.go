package harness

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/abrez-rizvi/operon-cli/internal/okf"
	"github.com/abrez-rizvi/operon-cli/internal/vault"
)

func TestInstallAndRemoveGlobalHooksPreservesSiblings(t *testing.T) {
	tmp := t.TempDir()
	hooksPath := filepath.Join(tmp, "hooks.json")
	if err := os.WriteFile(hooksPath, []byte(`{"orca-status":{"PreInvocation":[]}}`), 0o644); err != nil {
		t.Fatal(err)
	}

	exe := `C:\Program Files\Go Bin\operon.exe`
	if err := InstallGlobalHooksAt(hooksPath, exe, ""); err != nil {
		t.Fatalf("InstallGlobalHooksAt failed: %v", err)
	}
	data, err := os.ReadFile(hooksPath)
	if err != nil {
		t.Fatal(err)
	}
	var parsed map[string]json.RawMessage
	if err := json.Unmarshal(data, &parsed); err != nil {
		t.Fatalf("invalid JSON: %v", err)
	}
	if _, ok := parsed["orca-status"]; !ok {
		t.Fatal("expected sibling hook 'orca-status' to be preserved")
	}
	if _, ok := parsed[vault.HookKey]; !ok {
		t.Fatalf("expected hook %q to be installed", vault.HookKey)
	}
	if !strings.Contains(string(data), "operon.exe") {
		t.Fatalf("expected absolute executable path in hooks.json: %s", string(data))
	}
	if strings.Contains(string(data), "Stop") {
		t.Fatalf("unexpected Stop hook in hooks.json: %s", string(data))
	}

	// RemoveGlobalHooksAt keeps sibling hook.
	if err := RemoveGlobalHooksAt(hooksPath); err != nil {
		t.Fatalf("RemoveGlobalHooksAt failed: %v", err)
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
	if _, ok := parsed2["orca-status"]; !ok {
		t.Fatal("expected sibling hook to remain")
	}

	// Removing the sole hook deletes hooks.json.
	solePath := filepath.Join(tmp, "sole", "hooks.json")
	if err := InstallGlobalHooksAt(solePath, exe, filepath.Join(tmp, "my vault")); err != nil {
		t.Fatal(err)
	}
	if err := RemoveGlobalHooksAt(solePath); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(solePath); !os.IsNotExist(err) {
		t.Fatal("expected empty hooks.json to be deleted")
	}
}

func TestBuildHookCommandQuoting(t *testing.T) {
	cmd1 := BuildHookCommand(`C:\my tools\operon.exe`, "")
	if cmd1 != `"C:\my tools\operon.exe" check --hook` {
		t.Fatalf("unexpected command: %q", cmd1)
	}
	cmd2 := BuildHookCommand(`C:\my tools\operon.exe`, `D:\my vault`)
	if !strings.Contains(cmd2, `"C:\my tools\operon.exe" check --vault "D:\my vault" --hook`) {
		t.Fatalf("unexpected command with vault: %q", cmd2)
	}
}

func TestRunHookContracts(t *testing.T) {
	tmp := t.TempDir()
	vaultDir := filepath.Join(tmp, "vault")
	repoDir := filepath.Join(tmp, "repo")
	unlinkedDir := filepath.Join(tmp, "unlinked")
	t.Setenv(vault.VaultEnvVar, vaultDir)

	if _, err := vault.Init(vaultDir); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.MkdirAll(unlinkedDir, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := vault.Link(repoDir, vaultDir, "hook-test"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = vault.Unlink(repoDir) })

	// Malformed JSON fails open with {}.
	var out bytes.Buffer
	if err := RunHook(strings.NewReader("{bad"), &out, ""); err != nil {
		t.Fatalf("expected nil error on bad JSON, got %v", err)
	}
	if strings.TrimSpace(out.String()) != "{}" {
		t.Fatalf("expected {}, got %q", out.String())
	}

	// SessionStart in unlinked workspace injects link hint.
	out.Reset()
	unlinkedSess, _ := json.Marshal(map[string]any{
		"hookEventName": "SessionStart",
		"cwd":           unlinkedDir,
	})
	if err := RunHook(bytes.NewReader(unlinkedSess), &out, ""); err != nil {
		t.Fatal(err)
	}
	var sessOutUnlinked sessionStartOutput
	if err := json.Unmarshal(out.Bytes(), &sessOutUnlinked); err != nil {
		t.Fatalf("invalid SessionStart JSON %q: %v", out.String(), err)
	}
	if len(sessOutUnlinked.InjectSteps) != 1 || !strings.Contains(sessOutUnlinked.InjectSteps[0].SystemMessage.SystemMessage, "link") {
		t.Fatalf("expected unlinked SessionStart to mention link, got %q", out.String())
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
	if err := RunHook(bytes.NewReader(normalPayload), &out, ""); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "{}" {
		t.Fatalf("expected fast-path {} for non-.operon edit, got %q", out.String())
	}

	// Editing inside .operon/ via "Path" emits overwriteResult with SchemaHint.
	out.Reset()
	badPayload, _ := json.Marshal(map[string]any{
		"hookEventName": "PostToolUse",
		"cwd":           repoDir,
		"toolCall": map[string]any{
			"name": "write_file",
			"args": map[string]any{"Path": badFile},
		},
	})
	if err := RunHook(bytes.NewReader(badPayload), &out, ""); err != nil {
		t.Fatal(err)
	}
	var res postToolOutput
	if err := json.Unmarshal(out.Bytes(), &res); err != nil {
		t.Fatalf("invalid hook JSON %q: %v", out.String(), err)
	}
	if !strings.Contains(res.OverwriteResult, "OKF validation failed:") ||
		!strings.Contains(res.OverwriteResult, "project/bad.md:1:") ||
		!strings.Contains(res.OverwriteResult, okf.SchemaHint) {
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
	if err := RunHook(bytes.NewReader(targetFilePayload), &out, ""); err != nil {
		t.Fatal(err)
	}
	var res2 postToolOutput
	if err := json.Unmarshal(out.Bytes(), &res2); err != nil {
		t.Fatalf("invalid hook JSON %q: %v", out.String(), err)
	}
	if !strings.Contains(res2.OverwriteResult, "project/bad.md:1:") || !strings.Contains(res2.OverwriteResult, okf.SchemaHint) {
		t.Fatalf("expected TargetFile to trigger validation with SchemaHint, got %q", res2.OverwriteResult)
	}

	// Editing inside .operon/ with a leading UTF-8 BOM (e.g. PowerShell pipe) still works.
	out.Reset()
	bomPayload := append([]byte{0xEF, 0xBB, 0xBF}, badPayload...)
	if err := RunHook(bytes.NewReader(bomPayload), &out, ""); err != nil {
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
	if err := RunHook(bytes.NewReader(badPayload), &out, ""); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "{}" {
		t.Fatalf("expected {} after fixing note, got %q", out.String())
	}

	// Direct vault write validation via PostToolUse.
	vaultSkill := filepath.Join(vaultDir, "skills", "demo", "SKILL.md")
	if err := os.MkdirAll(filepath.Dir(vaultSkill), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(vaultSkill, []byte("---\ntype: skill\n---\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	vaultEditPayload, _ := json.Marshal(map[string]any{
		"hookEventName": "PostToolUse",
		"cwd":           unlinkedDir,
		"toolCall": map[string]any{
			"name": "write_file",
			"args": map[string]any{"Path": vaultSkill},
		},
	})
	if err := RunHook(bytes.NewReader(vaultEditPayload), &out, ""); err != nil {
		t.Fatal(err)
	}
	var resVault postToolOutput
	if err := json.Unmarshal(out.Bytes(), &resVault); err != nil {
		t.Fatalf("invalid vault hook JSON %q: %v", out.String(), err)
	}
	if !strings.Contains(resVault.OverwriteResult, "skills/demo/SKILL.md:1:") || !strings.Contains(resVault.OverwriteResult, okf.SchemaHint) {
		t.Fatalf("expected direct vault edit error with SchemaHint, got %q", resVault.OverwriteResult)
	}

	// SessionStart in linked repo rebuilds _index.md and injects instructions + SchemaHint.
	if err := os.Remove(filepath.Join(repoDir, vault.RepoDirName, vault.IndexFileName)); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	sessPayload, _ := json.Marshal(map[string]any{
		"hookEventName": "SessionStart",
		"cwd":           repoDir,
	})
	if err := RunHook(bytes.NewReader(sessPayload), &out, ""); err != nil {
		t.Fatal(err)
	}
	var sessOut sessionStartOutput
	if err := json.Unmarshal(out.Bytes(), &sessOut); err != nil {
		t.Fatalf("invalid SessionStart JSON %q: %v", out.String(), err)
	}
	if len(sessOut.InjectSteps) != 1 ||
		!strings.Contains(sessOut.InjectSteps[0].SystemMessage.SystemMessage, ".operon/_index.md") ||
		!strings.Contains(sessOut.InjectSteps[0].SystemMessage.SystemMessage, okf.SchemaHint) {
		t.Fatalf("unexpected linked SessionStart output: %q", out.String())
	}
	idx, err := os.ReadFile(filepath.Join(repoDir, vault.RepoDirName, vault.IndexFileName))
	if err != nil || !strings.Contains(string(idx), "Fixed") {
		t.Fatalf("expected SessionStart to rebuild _index.md with Fixed, got %q (err=%v)", string(idx), err)
	}
}
