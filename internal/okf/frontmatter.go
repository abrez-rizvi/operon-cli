package okf

import (
	"bytes"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"time"

	"gopkg.in/yaml.v3"
)

var (
	fenceRe     = regexp.MustCompile(`^---\s*$`)
	dateOnlyRe  = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}$`)
	yamlLineRe  = regexp.MustCompile(`line (\d+):`)
	h1HeadingRe = regexp.MustCompile(`^#\s+(.+?)\s*$`)

	validStatuses = map[string]bool{
		"active":     true,
		"draft":      true,
		"deprecated": true,
		"superseded": true,
	}

	validTrust = map[string]bool{
		"verified":   true,
		"inferred":   true,
		"unverified": true,
	}
)

// Issue describes a single OKF frontmatter validation failure with a 1-based line number.
type Issue struct {
	File    string
	Line    int
	Message string
}

// String formats the issue as file:line: message.
func (i Issue) String() string {
	return fmt.Sprintf("%s:%d: %s", i.File, i.Line, i.Message)
}

// Doc holds validated OKF frontmatter fields for a Markdown document.
type Doc struct {
	Type         string
	Title        string
	Description  string
	Status       string
	Updated      string
	UpdatedTime  time.Time
	Tags         []string
	Trust        string
	SupersededBy string
}

// ParseUpdated strictly validates YYYY-MM-DD or RFC3339 timestamps.
func ParseUpdated(raw string) (time.Time, bool) {
	s := strings.TrimSpace(raw)
	if dateOnlyRe.MatchString(s) {
		t, err := time.Parse("2006-01-02", s)
		if err != nil {
			return time.Time{}, false
		}
		return t.UTC(), true
	}
	if t, err := time.Parse(time.RFC3339, s); err == nil {
		return t.UTC(), true
	}
	if t, err := time.Parse(time.RFC3339Nano, s); err == nil {
		return t.UTC(), true
	}
	return time.Time{}, false
}

// ParseAndValidate parses YAML frontmatter using yaml.Node (preserving exact strings and line numbers)
// and enforces the 5 required OKF fields plus optional field schemas.
func ParseAndValidate(relPath string, content []byte) (Doc, []Issue) {
	text := normalizeLines(content)
	lines := strings.Split(text, "\n")

	if len(lines) == 0 || !fenceRe.MatchString(lines[0]) {
		return Doc{}, []Issue{{File: relPath, Line: 1, Message: "missing YAML frontmatter"}}
	}

	end := -1
	for i := 1; i < len(lines); i++ {
		if fenceRe.MatchString(lines[i]) {
			end = i
			break
		}
	}
	if end == -1 {
		return Doc{}, []Issue{{File: relPath, Line: 1, Message: "unterminated YAML frontmatter"}}
	}

	rawYAML := strings.Join(lines[1:end], "\n")
	var root yaml.Node
	if strings.TrimSpace(rawYAML) != "" {
		if err := yaml.Unmarshal([]byte(rawYAML), &root); err != nil {
			line := 2
			msg := strings.Split(err.Error(), "\n")[0]
			if m := yamlLineRe.FindStringSubmatch(msg); len(m) == 2 {
				if n, convErr := strconv.Atoi(m[1]); convErr == nil && n > 0 {
					line = n + 1
				}
			}
			msg = strings.TrimPrefix(msg, "yaml: ")
			msg = strings.TrimSpace(yamlLineRe.ReplaceAllString(msg, ""))
			return Doc{}, []Issue{{File: relPath, Line: line, Message: "invalid YAML: " + msg}}
		}
	}

	fields := map[string]struct {
		keyLine int
		val     *yaml.Node
	}{}

	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		body := root.Content[0]
		if body.Kind != yaml.MappingNode && body.Tag != "!!null" {
			line := body.Line + 1
			if line < 2 {
				line = 2
			}
			return Doc{}, []Issue{{File: relPath, Line: line, Message: "frontmatter must be a YAML mapping"}}
		}
		if body.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(body.Content); i += 2 {
				k := body.Content[i]
				v := body.Content[i+1]
				fields[k.Value] = struct {
					keyLine int
					val     *yaml.Node
				}{
					keyLine: k.Line + 1,
					val:     v,
				}
			}
		}
	}

	var doc Doc
	var issues []Issue

	addIssue := func(line int, msg string) {
		if line < 1 {
			line = 1
		}
		issues = append(issues, Issue{File: relPath, Line: line, Message: msg})
	}

	// Helper for required non-empty scalar string fields.
	reqString := func(key string, collapseWhitespace bool) string {
		f, ok := fields[key]
		if !ok {
			addIssue(1, fmt.Sprintf("missing required field %q", key))
			return ""
		}
		if f.val.Kind != yaml.ScalarNode || f.val.Tag == "!!null" {
			addIssue(f.keyLine, fmt.Sprintf("%s must be a non-empty string", key))
			return ""
		}
		s := strings.TrimSpace(f.val.Value)
		if collapseWhitespace {
			s = strings.Join(strings.Fields(s), " ")
		}
		if s == "" {
			addIssue(f.keyLine, fmt.Sprintf("%s must be a non-empty string", key))
			return ""
		}
		return s
	}

	doc.Type = reqString("type", false)
	doc.Title = reqString("title", true)
	doc.Description = reqString("description", true)

	// status: required enum
	if f, ok := fields["status"]; !ok {
		addIssue(1, `missing required field "status"`)
	} else if f.val.Kind != yaml.ScalarNode || f.val.Tag == "!!null" || !validStatuses[strings.TrimSpace(f.val.Value)] {
		addIssue(f.keyLine, `status must be one of: active, draft, deprecated, superseded`)
	} else {
		doc.Status = strings.TrimSpace(f.val.Value)
	}

	// updated: required strict YYYY-MM-DD or RFC3339 (allow !!str or !!timestamp only)
	if f, ok := fields["updated"]; !ok {
		addIssue(1, `missing required field "updated"`)
	} else if f.val.Kind != yaml.ScalarNode || (f.val.Tag != "!!str" && f.val.Tag != "!!timestamp") {
		addIssue(f.keyLine, "updated must be a YYYY-MM-DD or RFC3339 date/timestamp string")
	} else {
		raw := strings.TrimSpace(f.val.Value)
		t, valid := ParseUpdated(raw)
		if !valid {
			addIssue(f.keyLine, fmt.Sprintf("invalid updated timestamp %q (expected YYYY-MM-DD or RFC3339)", raw))
		} else {
			doc.Updated = raw
			doc.UpdatedTime = t
		}
	}

	// tags: optional sequence of non-empty scalar strings
	if f, ok := fields["tags"]; ok {
		if f.val.Kind != yaml.SequenceNode {
			addIssue(f.keyLine, "tags must be a list of strings")
		} else {
			for _, item := range f.val.Content {
				if item.Kind != yaml.ScalarNode || item.Tag == "!!null" || strings.TrimSpace(item.Value) == "" {
					line := item.Line + 1
					if line < 2 {
						line = f.keyLine
					}
					addIssue(line, "tags entries must be non-empty strings")
					continue
				}
				doc.Tags = append(doc.Tags, strings.TrimSpace(item.Value))
			}
		}
	}

	// trust: optional enum
	if f, ok := fields["trust"]; ok {
		if f.val.Kind != yaml.ScalarNode || f.val.Tag == "!!null" || !validTrust[strings.TrimSpace(f.val.Value)] {
			addIssue(f.keyLine, "trust must be one of: verified, inferred, unverified")
		} else {
			doc.Trust = strings.TrimSpace(f.val.Value)
		}
	}

	// superseded_by: optional non-empty scalar string
	if f, ok := fields["superseded_by"]; ok {
		if f.val.Kind != yaml.ScalarNode || f.val.Tag == "!!null" || strings.TrimSpace(f.val.Value) == "" {
			addIssue(f.keyLine, "superseded_by must be a non-empty string")
		} else {
			doc.SupersededBy = strings.TrimSpace(f.val.Value)
		}
	}

	return doc, issues
}

// BackfillSeedFrontmatter fills missing title, status, and updated fields inside existing
// valid YAML frontmatter during `operon init --seed`, preserving original line endings.
func BackfillSeedFrontmatter(content []byte, fallbackTitle string, mtime time.Time) ([]byte, bool) {
	hasBOM := bytes.HasPrefix(content, []byte{0xEF, 0xBB, 0xBF})
	raw := content
	if hasBOM {
		raw = content[3:]
	}
	eol := "\n"
	if bytes.Contains(raw, []byte("\r\n")) {
		eol = "\r\n"
	}

	normalized := strings.ReplaceAll(strings.ReplaceAll(string(raw), "\r\n", "\n"), "\r", "\n")
	lines := strings.Split(normalized, "\n")
	if len(lines) == 0 || !fenceRe.MatchString(lines[0]) {
		return content, false
	}

	end := -1
	for i := 1; i < len(lines); i++ {
		if fenceRe.MatchString(lines[i]) {
			end = i
			break
		}
	}
	if end == -1 {
		return content, false
	}

	rawYAML := strings.Join(lines[1:end], "\n")
	var root yaml.Node
	if strings.TrimSpace(rawYAML) != "" {
		if err := yaml.Unmarshal([]byte(rawYAML), &root); err != nil {
			return content, false
		}
	}

	keys := map[string]string{}
	if root.Kind == yaml.DocumentNode && len(root.Content) > 0 {
		body := root.Content[0]
		if body.Kind != yaml.MappingNode && body.Tag != "!!null" {
			return content, false
		}
		if body.Kind == yaml.MappingNode {
			for i := 0; i+1 < len(body.Content); i += 2 {
				k := body.Content[i]
				v := body.Content[i+1]
				if v.Kind == yaml.ScalarNode && v.Tag != "!!null" {
					keys[k.Value] = strings.TrimSpace(v.Value)
				} else {
					keys[k.Value] = ""
				}
			}
		}
	}

	var additions []string
	if _, ok := keys["title"]; !ok {
		title := firstH1(lines[end+1:])
		if title == "" {
			title = keys["name"]
		}
		if title == "" {
			title = fallbackTitle
		}
		additions = append(additions, "title: "+yamlQuoteIfNeeded(title))
	}
	if _, ok := keys["status"]; !ok {
		additions = append(additions, "status: active")
	}
	if _, ok := keys["updated"]; !ok {
		additions = append(additions, "updated: "+mtime.UTC().Format(time.RFC3339))
	}

	if len(additions) == 0 {
		return content, false
	}

	outLines := make([]string, 0, len(lines)+len(additions))
	outLines = append(outLines, lines[:end]...)
	outLines = append(outLines, additions...)
	outLines = append(outLines, lines[end:]...)

	rebuilt := strings.Join(outLines, eol)
	if hasBOM {
		return append([]byte{0xEF, 0xBB, 0xBF}, []byte(rebuilt)...), true
	}
	return []byte(rebuilt), true
}

func normalizeLines(b []byte) string {
	b = bytes.TrimPrefix(b, []byte{0xEF, 0xBB, 0xBF})
	s := strings.ReplaceAll(string(b), "\r\n", "\n")
	return strings.ReplaceAll(s, "\r", "\n")
}

func firstH1(bodyLines []string) string {
	for _, line := range bodyLines {
		if m := h1HeadingRe.FindStringSubmatch(line); len(m) == 2 {
			return strings.Join(strings.Fields(m[1]), " ")
		}
	}
	return ""
}

func yamlQuoteIfNeeded(s string) string {
	s = strings.Join(strings.Fields(s), " ")
	if s == "" {
		return `""`
	}
	// Quote when characters could confuse YAML scalars.
	if strings.ContainsAny(s, ":{}[],&*#?|-<>=!%@`\"'") {
		return strconv.Quote(s)
	}
	return s
}
