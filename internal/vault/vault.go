package vault

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"github.com/abrez-rizvi/operon-cli/internal/okf"
)

// ErrNoTarget is returned by ResolveCheckTarget when cwd is neither inside a linked repo nor inside the vault.
var ErrNoTarget = errors.New("not inside a linked .operon repo or vault (pass --vault to check a vault)")

// TargetKind indicates whether check operates on a linked repo or the central vault.
type TargetKind int

const (
	TargetRepo TargetKind = iota + 1
	TargetVault
)

// InitResult reports the outcome of vault initialization.
type InitResult struct {
	VaultPath string
	Check     CheckResult
}

// CheckResult reports the outcome of validating and indexing a vault or linked repo.
type CheckResult struct {
	IndexPath    string
	IndexWritten bool
	ValidCount   int
	Issues       []okf.Issue
}

// LinkResult reports the outcome of linking a repo to the central vault.
type LinkResult struct {
	RepoRoot   string
	VaultPath  string
	Slug       string
	ProjectDir string
	Check      CheckResult
}

// ResolveVaultPath resolves the central vault path: --vault > OPERON_VAULT > ~/.operon/vault.
func ResolveVaultPath(flagVault string) (string, error) {
	if s := strings.TrimSpace(flagVault); s != "" {
		return filepath.Abs(s)
	}
	if s := strings.TrimSpace(os.Getenv(VaultEnvVar)); s != "" {
		return filepath.Abs(s)
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return "", fmt.Errorf("cannot determine home directory: %w", err)
	}
	return filepath.Join(home, DefaultVaultParent, DefaultVaultSubdir), nil
}

func ensureVaultDirs(absVault string) error {
	for _, shelf := range GlobalShelves {
		if err := os.MkdirAll(filepath.Join(absVault, shelf), 0o755); err != nil {
			return err
		}
	}
	return os.MkdirAll(filepath.Join(absVault, ProjectsDirName), 0o755)
}

// Init creates central vault folders and builds <vault>/_index.md.
func Init(vaultPath string) (InitResult, error) {
	absVault, err := filepath.Abs(vaultPath)
	if err != nil {
		return InitResult{}, err
	}
	if err := ensureVaultDirs(absVault); err != nil {
		return InitResult{}, err
	}

	check, err := CheckVault(absVault)
	if err != nil {
		return InitResult{}, err
	}
	return InitResult{
		VaultPath: absVault,
		Check:     check,
	}, nil
}

// CheckVault validates all global shelves in vaultPath and updates <vault>/_index.md.
func CheckVault(vaultPath string) (CheckResult, error) {
	absVault, err := filepath.Abs(vaultPath)
	if err != nil {
		return CheckResult{}, err
	}
	if fi, err := os.Stat(absVault); err != nil || !fi.IsDir() {
		return CheckResult{}, fmt.Errorf("vault directory %s does not exist (run `%s init` first)", absVault, BinaryName)
	}

	var entries []IndexEntry
	var issues []okf.Issue
	for _, shelf := range GlobalShelves {
		e, iss, err := ScanShelf(filepath.Join(absVault, shelf), shelf+"/")
		if err != nil {
			return CheckResult{}, err
		}
		entries = append(entries, e...)
		issues = append(issues, iss...)
	}

	indexPath := filepath.Join(absVault, IndexFileName)
	written, err := WriteIndexIfChanged(indexPath, RenderVaultIndex(entries))
	if err != nil {
		return CheckResult{}, err
	}
	return CheckResult{
		IndexPath:    indexPath,
		IndexWritten: written,
		ValidCount:   len(entries),
		Issues:       issues,
	}, nil
}

// CheckRepo validates project/ and global/{knowledge,skills,workflows} in <repoRoot>/.operon/
// and updates <repoRoot>/.operon/_index.md.
func CheckRepo(repoRoot string) (CheckResult, error) {
	opDir := filepath.Join(repoRoot, RepoDirName)
	if fi, err := os.Stat(opDir); err != nil || !fi.IsDir() {
		return CheckResult{}, fmt.Errorf("%s is not linked (missing %s)", repoRoot, opDir)
	}

	projEntries, issues, err := ScanShelf(filepath.Join(opDir, ProjectDirName), ProjectDirName+"/")
	if err != nil {
		return CheckResult{}, err
	}

	var globalEntries []IndexEntry
	for _, shelf := range GlobalShelves {
		e, iss, err := ScanShelf(filepath.Join(opDir, GlobalDirName, shelf), GlobalDirName+"/"+shelf+"/")
		if err != nil {
			return CheckResult{}, err
		}
		globalEntries = append(globalEntries, e...)
		issues = append(issues, iss...)
	}

	indexPath := filepath.Join(opDir, IndexFileName)
	written, err := WriteIndexIfChanged(indexPath, RenderRepoIndex(projEntries, globalEntries))
	if err != nil {
		return CheckResult{}, err
	}
	return CheckResult{
		IndexPath:    indexPath,
		IndexWritten: written,
		ValidCount:   len(projEntries) + len(globalEntries),
		Issues:       issues,
	}, nil
}

// FindLinkedRepo walks up from cwd (skipping user home itself) looking for .operon/project or .operon/global.
func FindLinkedRepo(cwd string) (string, bool) {
	abs, err := filepath.Abs(cwd)
	if err != nil {
		return "", false
	}
	home, _ := os.UserHomeDir()
	homeClean := filepath.Clean(home)

	dir := filepath.Clean(abs)
	for {
		if homeClean == "" || !samePath(dir, homeClean) {
			opDir := filepath.Join(dir, RepoDirName)
			if pathExistsLstat(filepath.Join(opDir, ProjectDirName)) || pathExistsLstat(filepath.Join(opDir, GlobalDirName)) {
				return dir, true
			}
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", false
}

// ResolveCheckTarget selects repo mode vs vault mode for `operon check`.
func ResolveCheckTarget(cwd, flagVault string) (TargetKind, string, error) {
	if strings.TrimSpace(flagVault) != "" {
		vp, err := ResolveVaultPath(flagVault)
		if err != nil {
			return 0, "", err
		}
		if fi, err := os.Stat(vp); err != nil || !fi.IsDir() {
			return 0, "", fmt.Errorf("vault directory %s does not exist (run `%s init` first)", vp, BinaryName)
		}
		return TargetVault, vp, nil
	}

	if repo, ok := FindLinkedRepo(cwd); ok {
		return TargetRepo, repo, nil
	}

	vp, err := ResolveVaultPath("")
	if err == nil {
		absCwd, cwdErr := filepath.Abs(cwd)
		if cwdErr == nil && IsPathWithin(absCwd, vp) {
			if fi, statErr := os.Stat(vp); statErr == nil && fi.IsDir() {
				return TargetVault, vp, nil
			}
		}
	}

	return 0, "", ErrNoTarget
}

// Link auto-creates central vault folders if missing, mounts them into <repo>/.operon/ via
// junctions, hides .operon/ in .git/info/exclude, ensures projects/<slug>/.gitignore ignores
// _index.md, and builds _index.md.
func Link(cwd, vaultPath, slugArg string) (LinkResult, error) {
	absCwd, err := filepath.Abs(cwd)
	if err != nil {
		return LinkResult{}, err
	}
	root := absCwd
	if gr, ok := RepoRoot(absCwd); ok {
		root = gr
	}

	absVault, err := filepath.Abs(vaultPath)
	if err != nil {
		return LinkResult{}, err
	}
	if err := ensureVaultDirs(absVault); err != nil {
		return LinkResult{}, err
	}

	var slug string
	if strings.TrimSpace(slugArg) != "" {
		slug, err = SanitizeSlug(slugArg)
		if err != nil {
			return LinkResult{}, err
		}
	} else {
		slug = DefaultRepoSlug(root)
	}

	projectDir := filepath.Join(absVault, ProjectsDirName, slug)
	if err := os.MkdirAll(projectDir, 0o755); err != nil {
		return LinkResult{}, err
	}
	if err := ensureProjectGitignore(projectDir); err != nil {
		return LinkResult{}, err
	}

	opDir := filepath.Join(root, RepoDirName)
	globalDir := filepath.Join(opDir, GlobalDirName)
	if err := os.MkdirAll(globalDir, 0o755); err != nil {
		return LinkResult{}, err
	}

	if err := CreateDirLink(filepath.Join(opDir, ProjectDirName), projectDir); err != nil {
		return LinkResult{}, err
	}
	for _, shelf := range GlobalShelves {
		if err := CreateDirLink(filepath.Join(globalDir, shelf), filepath.Join(absVault, shelf)); err != nil {
			return LinkResult{}, err
		}
	}

	if err := AddLocalExcludes(root, []string{RepoDirName + "/"}); err != nil {
		return LinkResult{}, err
	}

	check, err := CheckRepo(root)
	if err != nil {
		return LinkResult{}, err
	}
	return LinkResult{
		RepoRoot:   root,
		VaultPath:  absVault,
		Slug:       slug,
		ProjectDir: projectDir,
		Check:      check,
	}, nil
}

// Unlink safely removes the 4 junctions, deletes .operon/, and removes .operon/ from .git/info/exclude.
// Never deletes any file inside the central vault.
func Unlink(cwd string) (string, error) {
	root, ok := FindLinkedRepo(cwd)
	if !ok {
		return "", fmt.Errorf("no linked %s directory found from %s", RepoDirName, cwd)
	}

	opDir := filepath.Join(root, RepoDirName)
	globalDir := filepath.Join(opDir, GlobalDirName)

	// Remove junctions first — never use os.RemoveAll on a directory containing junctions.
	if err := RemoveDirLink(filepath.Join(opDir, ProjectDirName)); err != nil {
		return root, err
	}
	for _, shelf := range GlobalShelves {
		if err := RemoveDirLink(filepath.Join(globalDir, shelf)); err != nil {
			return root, err
		}
	}

	_ = os.Remove(filepath.Join(opDir, IndexFileName))
	_ = os.Remove(globalDir)
	if err := os.Remove(opDir); err != nil && !os.IsNotExist(err) {
		return root, fmt.Errorf("could not remove %s (check for unexpected files inside): %w", opDir, err)
	}

	if err := RemoveLocalExcludes(root, []string{RepoDirName + "/", "/" + RepoDirName + "/"}); err != nil {
		return root, err
	}
	return root, nil
}

func ensureProjectGitignore(projectDir string) error {
	p := filepath.Join(projectDir, ".gitignore")
	raw, err := os.ReadFile(p)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	current := string(raw)
	for _, line := range strings.Split(strings.ReplaceAll(current, "\r\n", "\n"), "\n") {
		if strings.TrimSpace(line) == IndexFileName {
			return nil
		}
	}
	var b strings.Builder
	b.WriteString(current)
	if current != "" && !strings.HasSuffix(current, "\n") {
		b.WriteByte('\n')
	}
	b.WriteString(IndexFileName)
	b.WriteByte('\n')
	return os.WriteFile(p, []byte(b.String()), 0o644)
}

func pathExistsLstat(p string) bool {
	_, err := os.Lstat(p)
	return err == nil
}

func samePath(a, b string) bool {
	ac, bc := filepath.Clean(a), filepath.Clean(b)
	if runtime.GOOS == "windows" {
		return strings.EqualFold(ac, bc)
	}
	return ac == bc
}

// IsPathWithin reports whether target is equal to or nested inside base.
func IsPathWithin(target, base string) bool {
	t := filepath.Clean(target)
	b := filepath.Clean(base)
	if runtime.GOOS == "windows" {
		t = strings.ToLower(t)
		b = strings.ToLower(b)
	}
	if t == b {
		return true
	}
	sep := string(filepath.Separator)
	if !strings.HasSuffix(b, sep) {
		b += sep
	}
	return strings.HasPrefix(t, b)
}
