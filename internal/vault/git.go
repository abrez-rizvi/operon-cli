package vault

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

var (
	schemeRe   = regexp.MustCompile(`(?i)^[a-z+]+://`)
	userInfoRe = regexp.MustCompile(`^[^@/]+@`)
	scpColonRe = regexp.MustCompile(`^([^/:]+):`)
	gitExtRe   = regexp.MustCompile(`\.git/?$`)
	slugBadRe  = regexp.MustCompile(`[^a-z0-9._-]+`)
)

func tryGit(cwd string, args ...string) (string, bool) {
	cmdArgs := append([]string{"-c", "core.quotepath=false"}, args...)
	cmd := exec.Command("git", cmdArgs...)
	cmd.Dir = cwd
	out, err := cmd.Output()
	if err != nil {
		return "", false
	}
	return strings.TrimSpace(string(out)), true
}

// RepoRoot returns the git top-level directory for cwd, if inside a git repository.
func RepoRoot(cwd string) (string, bool) {
	out, ok := tryGit(cwd, "rev-parse", "--show-toplevel")
	if !ok || out == "" {
		return "", false
	}
	return filepath.Clean(out), true
}

// RemoteOriginURL returns remote.origin.url or "" if unavailable.
func RemoteOriginURL(root string) string {
	out, ok := tryGit(root, "config", "--get", "remote.origin.url")
	if !ok {
		return ""
	}
	return out
}

// NormalizeRemote normalizes SSH/HTTPS remotes to host/owner/repo.
func NormalizeRemote(raw string) string {
	s := strings.TrimSpace(raw)
	s = schemeRe.ReplaceAllString(s, "")
	s = userInfoRe.ReplaceAllString(s, "")
	// Replace host:owner/repo (SCP style) without touching host:port/owner/repo.
	if m := scpColonRe.FindStringSubmatchIndex(s); m != nil {
		after := s[m[1]:]
		if !hasPortPrefix(after) {
			s = s[m[2]:m[3]] + "/" + after
		}
	}
	s = gitExtRe.ReplaceAllString(s, "")
	s = strings.TrimRight(s, "/")
	return strings.ToLower(s)
}

func hasPortPrefix(s string) bool {
	i := 0
	for i < len(s) && s[i] >= '0' && s[i] <= '9' {
		i++
	}
	return i > 0 && i < len(s) && s[i] == '/'
}

// DefaultRepoSlug derives a safe project slug from remote.origin.url or directory basename.
func DefaultRepoSlug(root string) string {
	if remote := RemoteOriginURL(root); remote != "" {
		norm := NormalizeRemote(remote)
		parts := strings.Split(norm, "/")
		if len(parts) >= 2 {
			candidate := parts[len(parts)-2] + "-" + parts[len(parts)-1]
			if slug, err := cleanSlug(candidate); err == nil {
				return slug
			}
		}
	}
	base := filepath.Base(filepath.Clean(root))
	slug, err := cleanSlug(base)
	if err != nil {
		return "project"
	}
	return slug
}

// SanitizeSlug validates and normalizes an explicit repo slug, rejecting traversal or separators.
func SanitizeSlug(slug string) (string, error) {
	s := strings.TrimSpace(slug)
	if s == "" || s == "." || s == ".." {
		return "", fmt.Errorf("invalid repo slug %q", slug)
	}
	if strings.ContainsAny(s, `/\`) {
		return "", fmt.Errorf("repo slug %q must not contain path separators", slug)
	}
	return cleanSlug(s)
}

func cleanSlug(s string) (string, error) {
	s = strings.ToLower(strings.TrimSpace(s))
	s = slugBadRe.ReplaceAllString(s, "-")
	s = strings.Trim(s, "-.")
	if s == "" || s == "." || s == ".." {
		return "", fmt.Errorf("invalid repo slug")
	}
	return s, nil
}

// IsTracked reports whether relPath is tracked by git in root.
func IsTracked(root, relPath string) bool {
	if _, ok := RepoRoot(root); !ok {
		return false
	}
	_, ok := tryGit(root, "ls-files", "--error-unmatch", "--", relPath)
	return ok
}

// ExcludeFilePath returns the resolved path to .git/info/exclude for root.
func ExcludeFilePath(root string) (string, bool) {
	rel, ok := tryGit(root, "rev-parse", "--git-path", "info/exclude")
	if !ok || rel == "" {
		return "", false
	}
	if filepath.IsAbs(rel) {
		return filepath.Clean(rel), true
	}
	return filepath.Clean(filepath.Join(root, rel)), true
}

// AddLocalExcludes adds patterns to .git/info/exclude under ExcludeMarker (no-op outside git repos).
func AddLocalExcludes(root string, patterns []string) error {
	file, ok := ExcludeFilePath(root)
	if !ok {
		return nil
	}
	if err := os.MkdirAll(filepath.Dir(file), 0o755); err != nil {
		return err
	}
	raw, err := os.ReadFile(file)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	current := string(raw)
	existing := map[string]bool{}
	for _, line := range strings.Split(strings.ReplaceAll(current, "\r\n", "\n"), "\n") {
		existing[strings.TrimSpace(line)] = true
	}

	var missing []string
	seen := map[string]bool{}
	for _, p := range patterns {
		p = strings.TrimSpace(p)
		if p == "" || existing[p] || seen[p] {
			continue
		}
		seen[p] = true
		missing = append(missing, p)
	}
	if len(missing) == 0 {
		return nil
	}

	var b strings.Builder
	b.WriteString(current)
	if current != "" && !strings.HasSuffix(current, "\n") {
		b.WriteByte('\n')
	}
	if !existing[ExcludeMarker] {
		b.WriteString(ExcludeMarker)
		b.WriteByte('\n')
	}
	for _, p := range missing {
		b.WriteString(p)
		b.WriteByte('\n')
	}
	return os.WriteFile(file, []byte(b.String()), 0o644)
}

// RemoveLocalExcludes removes matching patterns (and ExcludeMarker if left orphaned) from .git/info/exclude.
func RemoveLocalExcludes(root string, patterns []string) error {
	file, ok := ExcludeFilePath(root)
	if !ok {
		return nil
	}
	raw, err := os.ReadFile(file)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil {
		return err
	}

	drop := map[string]bool{}
	for _, p := range patterns {
		drop[strings.TrimSpace(p)] = true
	}

	lines := strings.Split(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\n")
	if len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	var out []string
	for _, line := range lines {
		if drop[strings.TrimSpace(line)] {
			continue
		}
		out = append(out, line)
	}

	// Remove ExcludeMarker if it is now orphaned (immediately followed by EOF, blank line, or another comment).
	cleaned := make([]string, 0, len(out))
	for i, line := range out {
		if strings.TrimSpace(line) == ExcludeMarker {
			if i+1 >= len(out) {
				continue
			}
			next := strings.TrimSpace(out[i+1])
			if next == "" || strings.HasPrefix(next, "#") {
				continue
			}
		}
		cleaned = append(cleaned, line)
	}

	// Collapse trailing blank lines.
	for len(cleaned) > 0 && strings.TrimSpace(cleaned[len(cleaned)-1]) == "" {
		cleaned = cleaned[:len(cleaned)-1]
	}

	result := ""
	if len(cleaned) > 0 {
		result = strings.Join(cleaned, "\n") + "\n"
	}
	return os.WriteFile(file, []byte(result), 0o644)
}
