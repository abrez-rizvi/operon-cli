package vault

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

func TestNormalizeRemoteAndSanitizeSlug(t *testing.T) {
	cases := map[string]string{
		"git@github.com:Alice/My-Repo.git":            "github.com/alice/my-repo",
		"https://github.com/Alice/My-Repo.git/":       "github.com/alice/my-repo",
		"ssh://git@gitlab.com:2222/team/service.git":  "gitlab.com:2222/team/service",
		"https://user:pass@example.com/Org/Repo":      "example.com/org/repo",
	}
	for in, want := range cases {
		if got := NormalizeRemote(in); got != want {
			t.Errorf("NormalizeRemote(%q) = %q, want %q", in, got, want)
		}
	}

	if slug, err := SanitizeSlug("My_Repo.1"); err != nil || slug != "my_repo.1" {
		t.Fatalf("unexpected SanitizeSlug result: %q %v", slug, err)
	}
	for _, bad := range []string{"", ".", "..", "a/b", `a\b`, "---"} {
		if _, err := SanitizeSlug(bad); err == nil {
			t.Errorf("expected SanitizeSlug(%q) to fail", bad)
		}
	}
}

func TestIsExempt(t *testing.T) {
	exempt := []string{
		"project/README.md",
		"global/knowledge/index.md",
		"_index.md",
		"skills/ponytail/references/audit.md",
		"global/skills/tdd/references/seams.md",
		"global/skills/debug/scripts/notes.md",
		"global/skills/ui/assets/guide.md",
	}
	for _, p := range exempt {
		if !IsExempt(p) {
			t.Errorf("expected %q to be exempt", p)
		}
	}

	required := []string{
		"skills/ponytail/SKILL.md",
		"global/skills/ponytail/SKILL.md",
		"global/workflows/bug-fix/WORKFLOW.md",
		"project/notes.md",
		"project/references/design.md",
		"global/knowledge/auth/jwt.md",
	}
	for _, p := range required {
		if IsExempt(p) {
			t.Errorf("expected %q NOT to be exempt", p)
		}
	}
}

func TestWriteIndexIfChangedPreservesMtime(t *testing.T) {
	dir := t.TempDir()
	idx := filepath.Join(dir, IndexFileName)
	content := []byte("# Index\n\n## Global\n\n_None._\n")

	written, err := WriteIndexIfChanged(idx, content)
	if err != nil || !written {
		t.Fatalf("expected initial write (written=%v, err=%v)", written, err)
	}
	oldTime := time.Date(2025, 1, 1, 12, 0, 0, 0, time.UTC)
	if err := os.Chtimes(idx, oldTime, oldTime); err != nil {
		t.Fatal(err)
	}

	written2, err := WriteIndexIfChanged(idx, content)
	if err != nil || written2 {
		t.Fatalf("expected unchanged write to be skipped (written=%v, err=%v)", written2, err)
	}
	fi, err := os.Stat(idx)
	if err != nil {
		t.Fatal(err)
	}
	if !fi.ModTime().Equal(oldTime) {
		t.Fatalf("expected mtime %v to be preserved, got %v", oldTime, fi.ModTime())
	}

	written3, err := WriteIndexIfChanged(idx, []byte("# Index\n\nchanged\n"))
	if err != nil || !written3 {
		t.Fatalf("expected changed write to succeed (written=%v, err=%v)", written3, err)
	}
}

func TestInitSeedBackfillLinkSortQuarantineAndSafeUnlink(t *testing.T) {
	tmp := t.TempDir()
	seedDir := filepath.Join(tmp, "seed")
	vaultDir := filepath.Join(tmp, "vault")
	repoDir := filepath.Join(tmp, "repo")

	// Seed a skill missing status/updated and a supporting reference doc.
	skillDir := filepath.Join(seedDir, "skills", "demo")
	refDir := filepath.Join(skillDir, "references")
	if err := os.MkdirAll(refDir, 0o755); err != nil {
		t.Fatal(err)
	}
	skillPath := filepath.Join(skillDir, "SKILL.md")
	if err := os.WriteFile(skillPath, []byte("---\ntype: skill\nname: demo\ndescription: Demo skill\n---\n\n# Demo Skill\n"), 0o644); err != nil {
		t.Fatal(err)
	}
	seedTime := time.Date(2026, 6, 1, 9, 0, 0, 0, time.UTC)
	if err := os.Chtimes(skillPath, seedTime, seedTime); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(refDir, "extra.md"), []byte("# No frontmatter allowed here\n"), 0o644); err != nil {
		t.Fatal(err)
	}

	initRes, err := Init(vaultDir, seedDir)
	if err != nil {
		t.Fatalf("Init failed: %v", err)
	}
	if initRes.Backfilled != 1 {
		t.Fatalf("expected 1 backfilled file, got %d", initRes.Backfilled)
	}
	if len(initRes.Check.Issues) != 0 {
		t.Fatalf("expected 0 vault issues, got: %v", initRes.Check.Issues)
	}

	// Link repoDir (non-git folder works too).
	if err := os.MkdirAll(repoDir, 0o755); err != nil {
		t.Fatal(err)
	}
	linkRes, err := Link(repoDir, vaultDir, "my-app")
	if err != nil {
		t.Fatalf("Link failed: %v", err)
	}

	// Verify .gitignore in project dir ignores _index.md.
	gi, err := os.ReadFile(filepath.Join(linkRes.ProjectDir, ".gitignore"))
	if err != nil || !strings.Contains(string(gi), IndexFileName) {
		t.Fatalf("expected project .gitignore to contain %s, got %q (err=%v)", IndexFileName, string(gi), err)
	}

	// Write older valid note, newer deprecated note, and invalid note through the junction!
	older := "---\ntype: knowledge\ntitle: Older Note\ndescription: First note\nstatus: active\nupdated: 2026-08-01\n---\n"
	newer := "---\ntype: decision\ntitle: Newer Note\ndescription: Second note\nstatus: deprecated\nupdated: 2026-12-01\n---\n"
	invalid := "---\ntype: knowledge\ntitle: Broken\n---\n"
	if err := os.WriteFile(filepath.Join(repoDir, RepoDirName, ProjectDirName, "older.md"), []byte(older), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, RepoDirName, ProjectDirName, "newer.md"), []byte(newer), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(repoDir, RepoDirName, ProjectDirName, "broken.md"), []byte(invalid), 0o644); err != nil {
		t.Fatal(err)
	}

	chk, err := CheckRepo(repoDir)
	if err != nil {
		t.Fatalf("CheckRepo failed: %v", err)
	}
	if len(chk.Issues) == 0 {
		t.Fatal("expected issues for broken.md")
	}

	idxBytes, err := os.ReadFile(chk.IndexPath)
	if err != nil {
		t.Fatal(err)
	}
	idx := string(idxBytes)
	newerPos := strings.Index(idx, "Newer Note")
	olderPos := strings.Index(idx, "Older Note")
	if newerPos == -1 || olderPos == -1 || newerPos > olderPos {
		t.Fatalf("expected Newer Note before Older Note in _index.md:\n%s", idx)
	}
	if !strings.Contains(idx, "[deprecated]") {
		t.Fatalf("expected [deprecated] suffix in _index.md:\n%s", idx)
	}
	if strings.Contains(idx, "broken.md") {
		t.Fatalf("expected broken.md to be quarantined from _index.md:\n%s", idx)
	}
	if !strings.Contains(idx, "global/skills/demo/SKILL.md") {
		t.Fatalf("expected seeded skill in _index.md:\n%s", idx)
	}

	// Safe unlink must remove .operon/ without deleting vault files.
	if _, err := Unlink(repoDir); err != nil {
		t.Fatalf("Unlink failed: %v", err)
	}
	if _, err := os.Lstat(filepath.Join(repoDir, RepoDirName)); !os.IsNotExist(err) {
		t.Fatalf("expected %s to be removed after Unlink", RepoDirName)
	}
	for _, preserved := range []string{
		filepath.Join(linkRes.ProjectDir, "older.md"),
		filepath.Join(linkRes.ProjectDir, "newer.md"),
		filepath.Join(linkRes.ProjectDir, "broken.md"),
		filepath.Join(vaultDir, "skills", "demo", "SKILL.md"),
	} {
		if _, err := os.Stat(preserved); err != nil {
			t.Errorf("vault file missing after Unlink: %s (%v)", preserved, err)
		}
	}
}

func TestResolveCheckTarget(t *testing.T) {
	tmp := t.TempDir()
	fakeVault := filepath.Join(tmp, "vault")
	t.Setenv(VaultEnvVar, fakeVault)
	if _, err := Init(fakeVault, ""); err != nil {
		t.Fatal(err)
	}

	// Inside vault -> TargetVault
	kind, target, err := ResolveCheckTarget(filepath.Join(fakeVault, "skills"), "")
	if err != nil || kind != TargetVault || !samePath(target, fakeVault) {
		t.Fatalf("expected TargetVault %s, got kind=%v target=%s err=%v", fakeVault, kind, target, err)
	}

	// Explicit --vault -> TargetVault
	kind, target, err = ResolveCheckTarget(tmp, fakeVault)
	if err != nil || kind != TargetVault || !samePath(target, fakeVault) {
		t.Fatalf("expected TargetVault with flag, got kind=%v target=%s err=%v", kind, target, err)
	}

	// Outside repo and vault -> ErrNoTarget
	outside := filepath.Join(tmp, "outside")
	if err := os.MkdirAll(outside, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, _, err := ResolveCheckTarget(outside, ""); err != ErrNoTarget {
		t.Fatalf("expected ErrNoTarget, got %v", err)
	}

	// Inside linked repo subdir -> TargetRepo
	repo := filepath.Join(tmp, "repo")
	sub := filepath.Join(repo, "a", "b")
	if err := os.MkdirAll(sub, 0o755); err != nil {
		t.Fatal(err)
	}
	if _, err := Link(repo, fakeVault, "test-repo"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _, _ = Unlink(repo) })

	kind, target, err = ResolveCheckTarget(sub, "")
	if err != nil || kind != TargetRepo || !samePath(target, repo) {
		t.Fatalf("expected TargetRepo %s, got kind=%v target=%s err=%v", repo, kind, target, err)
	}
}
