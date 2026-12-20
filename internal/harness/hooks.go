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

	"github.com/abrez-rizvi/operon-cli/internal/okf"
	"github.com/abrez-rizvi/operon-cli/internal/vault"
)

const postToolMatch = "write_file|edit_file|replace_file_content|multi_replace_file_content"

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

type systemMessageBody struct {
	SystemMessage string `json:"systemMessage"`
}

type injectedStep struct {
	SystemMessage systemMessageBody `json:"systemMessage"`
}

type sessionStartOutput struct {
	InjectSteps []injectedStep `json:"injectSteps"`
}

type postToolOutput struct {
	OverwriteResult string `json:"overwriteResult"`
}

// GlobalHooksPath returns OPERON_HOOKS_FILE when set, else ~/.gemini/config/hooks.json.
func GlobalHooksPath() (string, error) {
	if p := strings.TrimSpace(os.Getenv(vault.HooksEnvVar)); p != "" {
		return filepath.Abs(p)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory: %w", err)
	}
	return filepath.Join(home, ".gemini", "config", "hooks.json"), nil
}

// BuildHookCommand constructs the hook command using an absolute binary path.
// On Windows with --vault (4 quote chars), prefixing `call` prevents `cmd /c`
// from stripping the first and last quote around paths with spaces.
func BuildHookCommand(exePath, customVault string) string {
	exe := strings.TrimSpace(exePath)
	if exe == "" {
		exe = vault.BinaryName
	}
	cv := strings.TrimSpace(customVault)
	if cv == "" {
		return fmt.Sprintf(`"%s" check --hook`, exe)
	}
	if runtime.GOOS == "windows" {
		return fmt.Sprintf(`call "%s" check --vault "%s" --hook`, exe, cv)
	}
	return fmt.Sprintf(`"%s" check --vault "%s" --hook`, exe, cv)
}

// InstallGlobalHooks merges the "operon" entry into GlobalHooksPath() and returns that path.
func InstallGlobalHooks(exePath, customVault string) (string, error) {
	p, err := GlobalHooksPath()
	if err != nil {
		return "", err
	}
	if err := InstallGlobalHooksAt(p, exePath, customVault); err != nil {
		return "", err
	}
	return p, nil
}

// InstallGlobalHooksAt merges the "operon" entry into hooksPath without clobbering siblings.
func InstallGlobalHooksAt(hooksPath, exePath, customVault string) error {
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

	cmd := BuildHookCommand(exePath, customVault)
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

// RemoveGlobalHooksAt deletes only the "operon" entry from hooksPath, preserving sibling hooks.
func RemoveGlobalHooksAt(hooksPath string) error {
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
func RunHook(stdin io.Reader, stdout io.Writer, flagVault string) error {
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
		exePath, err := os.Executable()
		if err != nil || strings.TrimSpace(exePath) == "" {
			exePath = vault.BinaryName
		}
		if repo, ok := vault.FindLinkedRepo(in.Cwd); ok {
			_, _ = vault.CheckRepo(repo)
			msg := "Knowledge vault mounted at .operon/. Read .operon/_index.md for project and global context. Write project notes under .operon/project/; only edit .operon/global/ when explicitly asked. " + okf.SchemaHint
			return writeSessionMessage(stdout, msg)
		}
		vp, _ := vault.ResolveVaultPath(flagVault)
		msg := fmt.Sprintf("Personal knowledge vault available (vault: %s). If this workspace needs vault context or project notes, run: \"%s\" link", vp, exePath)
		return writeSessionMessage(stdout, msg)

	case "PostToolUse":
		edited := extractEditedPath(in.ToolCall.Args)
		if edited == "" {
			return writeEmpty(stdout)
		}
		absEdited := edited
		if !filepath.IsAbs(absEdited) {
			absEdited = filepath.Join(in.Cwd, absEdited)
		}
		absEdited = filepath.Clean(absEdited)

		var (
			res vault.CheckResult
			ok  bool
		)
		if isInsideRepoDir(edited) {
			if repo, found := resolveHookRepo(in.Cwd, absEdited); found {
				var cErr error
				res, cErr = vault.CheckRepo(repo)
				ok = cErr == nil
			}
		} else if vp, vErr := vault.ResolveVaultPath(flagVault); vErr == nil && vault.IsPathWithin(absEdited, vp) {
			var cErr error
			res, cErr = vault.CheckVault(vp)
			ok = cErr == nil
		} else {
			// Fast path: exit immediately with zero disk work for normal code edits.
			return writeEmpty(stdout)
		}

		if !ok || len(res.Issues) == 0 {
			return writeEmpty(stdout)
		}

		var msg strings.Builder
		msg.WriteString("OKF validation failed:")
		for _, iss := range res.Issues {
			msg.WriteByte('\n')
			msg.WriteString(iss.String())
		}
		msg.WriteByte('\n')
		msg.WriteString(okf.SchemaHint)
		return json.NewEncoder(stdout).Encode(postToolOutput{OverwriteResult: msg.String()})

	default:
		return writeEmpty(stdout)
	}
}

func writeEmpty(w io.Writer) error {
	_, err := io.WriteString(w, "{}\n")
	return err
}

func writeSessionMessage(w io.Writer, msg string) error {
	return json.NewEncoder(w).Encode(sessionStartOutput{
		InjectSteps: []injectedStep{
			{SystemMessage: systemMessageBody{SystemMessage: msg}},
		},
	})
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

func resolveHookRepo(cwd, absEdited string) (string, bool) {
	if repo, ok := vault.FindLinkedRepo(cwd); ok {
		return repo, true
	}
	if filepath.IsAbs(absEdited) {
		dir := filepath.Dir(filepath.Clean(absEdited))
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
