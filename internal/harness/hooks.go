package harness

import (
	"bytes"
	"encoding/json"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"operon/internal/vault"
)

const (
	hooksRelPath  = ".agents/hooks.json"
	postToolMatch = "write_file|edit_file|replace_file_content|multi_replace_file_content"
)

type hookCommand struct {
	Type    string `json:"type"`
	Command string `json:"command"`
	Timeout int    `json:"timeout"`
}

type hookGroup struct {
	Matcher string        `json:"matcher"`
	Hooks   []hookCommand `json:"hooks"`
}

type operonHookSpec struct {
	SessionStart []hookCommand `json:"SessionStart"`
	PostToolUse  []hookGroup   `json:"PostToolUse"`
}

type hookInput struct {
	HookEventName string `json:"hookEventName"`
	Cwd           string `json:"cwd"`
	ToolCall      struct {
		Name string         `json:"name"`
		Args map[string]any `json:"args"`
	} `json:"toolCall"`
}

type postToolOutput struct {
	OverwriteResult string `json:"overwriteResult"`
}

// InstallHooks merges the "operon" entry into <repoRoot>/.agents/hooks.json without clobbering siblings.
func InstallHooks(repoRoot string) error {
	hooksPath := filepath.Join(repoRoot, filepath.FromSlash(hooksRelPath))
	if err := os.MkdirAll(filepath.Dir(hooksPath), 0o755); err != nil {
		return err
	}

	rootMap := map[string]json.RawMessage{}
	raw, err := os.ReadFile(hooksPath)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &rootMap); err != nil {
			return fmt.Errorf("invalid existing %s: %w", hooksPath, err)
		}
	}

	cmd := vault.BinaryName + " check --hook"
	spec := operonHookSpec{
		SessionStart: []hookCommand{
			{Type: "command", Command: cmd, Timeout: 10},
		},
		PostToolUse: []hookGroup{
			{
				Matcher: postToolMatch,
				Hooks: []hookCommand{
					{Type: "command", Command: cmd, Timeout: 10},
				},
			},
		},
	}

	specBytes, err := json.Marshal(spec)
	if err != nil {
		return err
	}
	rootMap[vault.HookKey] = specBytes

	out, err := json.MarshalIndent(rootMap, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(hooksPath, append(out, '\n'), 0o644)
}

// RemoveHooks removes the "operon" entry from <repoRoot>/.agents/hooks.json.
// Deletes hooks.json (and .agents/ if empty) when no sibling hooks remain.
func RemoveHooks(repoRoot string) error {
	hooksPath := filepath.Join(repoRoot, filepath.FromSlash(hooksRelPath))
	raw, err := os.ReadFile(hooksPath)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}

	rootMap := map[string]json.RawMessage{}
	if len(strings.TrimSpace(string(raw))) > 0 {
		if err := json.Unmarshal(raw, &rootMap); err != nil {
			return fmt.Errorf("invalid existing %s: %w", hooksPath, err)
		}
	}

	delete(rootMap, vault.HookKey)
	if len(rootMap) == 0 {
		if err := os.Remove(hooksPath); err != nil && !os.IsNotExist(err) {
			return err
		}
		_ = os.Remove(filepath.Dir(hooksPath)) // Succeeds only if .agents/ is empty.
		return nil
	}

	out, err := json.MarshalIndent(rootMap, "", "  ")
	if err != nil {
		return err
	}
	return os.WriteFile(hooksPath, append(out, '\n'), 0o644)
}

// RunHook handles Antigravity/Gemini hook JSON on stdin/stdout.
// Always emits strict camelCase JSON and fails open (returns nil).
func RunHook(stdin io.Reader, stdout io.Writer) error {
	raw, err := io.ReadAll(stdin)
	if err != nil {
		return writeEmpty(stdout)
	}
	raw = bytes.TrimPrefix(raw, []byte{0xEF, 0xBB, 0xBF})

	var in hookInput
	if err := json.Unmarshal(raw, &in); err != nil || strings.TrimSpace(in.Cwd) == "" {
		return writeEmpty(stdout)
	}

	switch in.HookEventName {
	case "SessionStart":
		if repo, ok := vault.FindLinkedRepo(in.Cwd); ok {
			_, _ = vault.CheckRepo(repo)
		}
		return writeEmpty(stdout)

	case "PostToolUse":
		edited := extractEditedPath(in.ToolCall.Args)
		// Fast path: exit immediately with zero disk work for non-.operon edits.
		if !isInsideRepoDir(edited) {
			return writeEmpty(stdout)
		}

		repo, ok := resolveHookRepo(in.Cwd, edited)
		if !ok {
			return writeEmpty(stdout)
		}
		res, err := vault.CheckRepo(repo)
		if err != nil || len(res.Issues) == 0 {
			return writeEmpty(stdout)
		}

		var msg strings.Builder
		msg.WriteString("OKF validation failed:")
		for _, iss := range res.Issues {
			msg.WriteByte('\n')
			msg.WriteString(iss.String())
		}
		return json.NewEncoder(stdout).Encode(postToolOutput{OverwriteResult: msg.String()})

	default:
		return writeEmpty(stdout)
	}
}

func writeEmpty(w io.Writer) error {
	_, err := io.WriteString(w, "{}\n")
	return err
}

func extractEditedPath(args map[string]any) string {
	for _, key := range []string{"Path", "TargetFile", "path", "filePath"} {
		if v, ok := args[key]; ok {
			if s, ok := v.(string); ok && strings.TrimSpace(s) != "" {
				return s
			}
		}
	}
	return ""
}

func isInsideRepoDir(p string) bool {
	if strings.TrimSpace(p) == "" {
		return false
	}
	norm := strings.ReplaceAll(p, "\\", "/")
	if runtime.GOOS == "windows" {
		norm = strings.ToLower(norm)
	}
	target := strings.ToLower(vault.RepoDirName)
	if runtime.GOOS != "windows" {
		target = vault.RepoDirName
	}
	for _, seg := range strings.Split(norm, "/") {
		if seg == target {
			return true
		}
	}
	return false
}

func resolveHookRepo(cwd, editedPath string) (string, bool) {
	if repo, ok := vault.FindLinkedRepo(cwd); ok {
		return repo, true
	}
	if filepath.IsAbs(editedPath) {
		norm := filepath.Clean(editedPath)
		dir := filepath.Dir(norm)
		for {
			if base := filepath.Base(dir); strings.EqualFold(base, vault.RepoDirName) {
				parent := filepath.Dir(dir)
				if repo, ok := vault.FindLinkedRepo(parent); ok {
					return repo, true
				}
				break
			}
			parent := filepath.Dir(dir)
			if parent == dir {
				break
			}
			dir = parent
		}
	}
	return "", false
}
