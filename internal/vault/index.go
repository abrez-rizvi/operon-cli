package vault

import (
	"bytes"
	"fmt"
	"os"
	"path"
	"path/filepath"
	"sort"
	"strings"

	"github.com/abrez-rizvi/operon-cli/internal/okf"
)

// IndexEntry represents a validated OKF document rendered into _index.md.
type IndexEntry struct {
	RelPath string // POSIX path relative to .operon/ or <vault>/
	Doc     okf.Doc
}

var exemptBasenames = map[string]bool{
	"readme.md": true,
	"index.md":  true,
	"_index.md": true,
}

var supportingDirs = map[string]bool{
	"references": true,
	"scripts":    true,
	"assets":     true,
}

// IsExempt reports whether a POSIX relative path is exempt from OKF validation.
func IsExempt(relPosix string) bool {
	p := path.Clean(strings.ReplaceAll(relPosix, "\\", "/"))
	base := strings.ToLower(path.Base(p))
	if exemptBasenames[base] {
		return true
	}
	if base == "skill.md" || base == "workflow.md" {
		return false
	}

	parts := strings.Split(p, "/")
	// Exempt supporting files under skills/<name>/{references,scripts,assets}/**
	// or global/skills/<name>/{references,scripts,assets}/**.
	for i := 0; i < len(parts); i++ {
		if parts[i] == "skills" && (i == 0 || (i == 1 && parts[0] == GlobalDirName)) {
			// parts[i+1] is <name>; inspect segments strictly after <name> and before filename.
			for j := i + 2; j < len(parts)-1; j++ {
				if supportingDirs[strings.ToLower(parts[j])] {
					return true
				}
			}
			break
		}
	}
	return false
}

// walkMarkdownDir recursively lists .md files under dir using os.ReadDir.
// It enters dir itself even when dir is a Windows junction, skips hidden dot-dirs,
// and skips nested symlinks/junctions to prevent cycles.
func walkMarkdownDir(dir string) ([]string, error) {
	if _, err := os.Stat(dir); os.IsNotExist(err) {
		return nil, nil
	} else if err != nil {
		return nil, err
	}

	var out []string
	var walk func(cur, relPrefix string) error
	walk = func(cur, relPrefix string) error {
		entries, err := os.ReadDir(cur)
		if err != nil {
			return err
		}
		for _, e := range entries {
			name := e.Name()
			if strings.HasPrefix(name, ".") {
				continue
			}
			full := filepath.Join(cur, name)
			rel := name
			if relPrefix != "" {
				rel = relPrefix + "/" + name
			}
			if e.IsDir() {
				// Avoid recursing into nested symlinks/junctions.
				isLink, err := IsDirLink(full)
				if err != nil {
					return err
				}
				if isLink {
					continue
				}
				if err := walk(full, rel); err != nil {
					return err
				}
				continue
			}
			if !strings.EqualFold(filepath.Ext(name), ".md") {
				continue
			}
			// Guard against nested symlink-to-directory misreported as non-dir on Windows.
			if isLink, err := IsDirLink(full); err == nil && isLink {
				continue
			}
			out = append(out, rel)
		}
		return nil
	}

	if err := walk(dir, ""); err != nil {
		return nil, err
	}
	sort.Strings(out)
	return out, nil
}

// ScanShelf validates all non-exempt Markdown files in shelfDir and returns valid entries and issues.
func ScanShelf(shelfDir, prefix string) ([]IndexEntry, []okf.Issue, error) {
	rels, err := walkMarkdownDir(shelfDir)
	if err != nil {
		return nil, nil, err
	}

	var entries []IndexEntry
	var issues []okf.Issue
	for _, rel := range rels {
		fullRel := prefix + rel
		if IsExempt(fullRel) {
			continue
		}
		data, err := os.ReadFile(filepath.Join(shelfDir, filepath.FromSlash(rel)))
		if err != nil {
			return nil, nil, err
		}
		doc, docIssues := okf.ParseAndValidate(fullRel, data)
		if len(docIssues) > 0 {
			issues = append(issues, docIssues...)
			continue // Quarantine invalid files out of _index.md.
		}
		entries = append(entries, IndexEntry{
			RelPath: fullRel,
			Doc:     doc,
		})
	}
	return entries, issues, nil
}

func sortEntries(entries []IndexEntry) {
	sort.Slice(entries, func(i, j int) bool {
		if !entries[i].Doc.UpdatedTime.Equal(entries[j].Doc.UpdatedTime) {
			return entries[i].Doc.UpdatedTime.After(entries[j].Doc.UpdatedTime)
		}
		return entries[i].RelPath < entries[j].RelPath
	})
}

func writeSection(b *strings.Builder, heading string, entries []IndexEntry) {
	b.WriteString("## ")
	b.WriteString(heading)
	b.WriteString("\n\n")
	if len(entries) == 0 {
		b.WriteString("_None._\n")
		return
	}
	sortEntries(entries)
	for _, e := range entries {
		suffix := ""
		if e.Doc.Status != "active" {
			suffix = fmt.Sprintf(" [%s]", e.Doc.Status)
		}
		fmt.Fprintf(b, "- [%s] [%s] [%s](%s) — %s%s\n",
			e.Doc.Updated, e.Doc.Type, e.Doc.Title, e.RelPath, e.Doc.Description, suffix)
	}
}

// RenderRepoIndex renders <repo>/.operon/_index.md grouped by project/ then global/.
func RenderRepoIndex(projectEntries, globalEntries []IndexEntry) []byte {
	var b strings.Builder
	b.WriteString("# Index\n\n")
	writeSection(&b, "Project", projectEntries)
	b.WriteByte('\n')
	writeSection(&b, "Global", globalEntries)
	return []byte(b.String())
}

// RenderVaultIndex renders <vault>/_index.md for global shelves.
func RenderVaultIndex(globalEntries []IndexEntry) []byte {
	var b strings.Builder
	b.WriteString("# Index\n\n")
	writeSection(&b, "Global", globalEntries)
	return []byte(b.String())
}

// WriteIndexIfChanged skips writing when content matches disk so file mtime stays accurate.
func WriteIndexIfChanged(indexPath string, content []byte) (bool, error) {
	existing, err := os.ReadFile(indexPath)
	if err == nil && bytes.Equal(existing, content) {
		return false, nil
	}
	if err != nil && !os.IsNotExist(err) {
		return false, err
	}
	if err := os.MkdirAll(filepath.Dir(indexPath), 0o755); err != nil {
		return false, err
	}
	if err := os.WriteFile(indexPath, content, 0o644); err != nil {
		return false, err
	}
	return true, nil
}
