package okf

import (
	"strings"
	"testing"
	"time"
)

func TestParseAndValidateValid(t *testing.T) {
	src := `---
type: skill
name: grilling
title: Grilling — Plan Alignment
description: >-
  Stress-tests plans and decisions
  through interview rounds.
status: active
updated: 2026-12-20T18:00:00Z
tags: [planning, alignment]
trust: verified
superseded_by: ./new.md
triggers: [grill]
---

# Body
`
	doc, issues := ParseAndValidate("skills/grilling/SKILL.md", []byte(src))
	if len(issues) != 0 {
		t.Fatalf("expected no issues, got: %v", issues)
	}
	if doc.Type != "skill" || doc.Status != "active" || doc.Trust != "verified" || doc.SupersededBy != "./new.md" {
		t.Fatalf("unexpected doc fields: %+v", doc)
	}
	if doc.Description != "Stress-tests plans and decisions through interview rounds." {
		t.Fatalf("unexpected description: %q", doc.Description)
	}
	if len(doc.Tags) != 2 || doc.Tags[0] != "planning" || doc.Tags[1] != "alignment" {
		t.Fatalf("unexpected tags: %+v", doc.Tags)
	}
	if doc.Updated != "2026-12-20T18:00:00Z" || doc.UpdatedTime.Year() != 2026 {
		t.Fatalf("unexpected updated: %q %v", doc.Updated, doc.UpdatedTime)
	}

	dateOnly := "---\ntype: note\ntitle: T\ndescription: D\nstatus: draft\nupdated: 2026-12-20\n---\n"
	doc2, issues2 := ParseAndValidate("note.md", []byte(dateOnly))
	if len(issues2) != 0 {
		t.Fatalf("expected YYYY-MM-DD to be valid, got: %v", issues2)
	}
	if doc2.Updated != "2026-12-20" || doc2.UpdatedTime.Format("2006-01-02") != "2026-12-20" {
		t.Fatalf("unexpected date-only updated: %q %v", doc2.Updated, doc2.UpdatedTime)
	}
}

func TestParseAndValidateBOMCRLFAndExactLines(t *testing.T) {
	// Line 1: ---
	// Line 2: type: knowledge
	// Line 3: title: Test
	// Line 4: description: Desc
	// Line 5: status: bogus
	// Line 6: updated: 2026-02-30
	// Line 7: trust: maybe
	// Line 8: tags: not-a-list
	// Line 9: ---
	src := "\xef\xbb\xbf---\r\n" +
		"type: knowledge\r\n" +
		"title: Test\r\n" +
		"description: Desc\r\n" +
		"status: bogus\r\n" +
		"updated: 2026-02-30\r\n" +
		"trust: maybe\r\n" +
		"tags: not-a-list\r\n" +
		"---\r\nBody\r\n"

	_, issues := ParseAndValidate("project/bad.md", []byte(src))
	if len(issues) != 4 {
		t.Fatalf("expected 4 issues, got %d: %v", len(issues), issues)
	}

	wantLines := map[int]string{
		5: "status",
		6: "updated",
		7: "trust",
		8: "tags",
	}
	for _, iss := range issues {
		sub, ok := wantLines[iss.Line]
		if !ok {
			t.Errorf("unexpected issue line: %s", iss)
			continue
		}
		if !strings.Contains(iss.Message, sub) {
			t.Errorf("expected line %d message to mention %q, got %q", iss.Line, sub, iss.Message)
		}
		delete(wantLines, iss.Line)
	}
	if len(wantLines) != 0 {
		t.Errorf("missing expected line issues: %v", wantLines)
	}
}

func TestParseAndValidateInvalidUpdatedFormats(t *testing.T) {
	badDates := []string{
		"2026-02-30",
		"2026",
		"2026/12/20",
		`"2026-12-20 18:00:00"`,
		"20261220",
		"true",
		"null",
	}
	for _, raw := range badDates {
		src := "---\ntype: note\ntitle: T\ndescription: D\nstatus: active\nupdated: " + raw + "\n---\n"
		_, issues := ParseAndValidate("bad.md", []byte(src))
		if len(issues) == 0 {
			t.Errorf("expected updated: %s to fail validation", raw)
			continue
		}
		if issues[0].Line != 6 {
			t.Errorf("updated: %s reported line %d, want 6 (%s)", raw, issues[0].Line, issues[0])
		}
	}
}

func TestParseAndValidateMissingAndSyntaxErrors(t *testing.T) {
	if _, issues := ParseAndValidate("no-fm.md", []byte("# Hello\n")); len(issues) != 1 || issues[0].Line != 1 {
		t.Fatalf("expected missing frontmatter at line 1, got %v", issues)
	}
	if _, issues := ParseAndValidate("unterm.md", []byte("---\ntype: note\n")); len(issues) != 1 || issues[0].Line != 1 {
		t.Fatalf("expected unterminated frontmatter at line 1, got %v", issues)
	}
	badIndent := "---\ntype: note\ntitle: foo\n  bad: indent\n---\n"
	_, issues := ParseAndValidate("bad-indent.md", []byte(badIndent))
	if len(issues) != 1 || !strings.Contains(issues[0].Message, "invalid YAML") {
		t.Fatalf("expected YAML syntax error, got %v", issues)
	}
	if issues[0].Line != 4 {
		t.Fatalf("expected YAML error at line 4, got line %d (%s)", issues[0].Line, issues[0])
	}
	if strings.Contains(issues[0].Message, "yaml: line") {
		t.Fatalf("expected redundant yaml line prefix to be stripped, got %q", issues[0].Message)
	}

	unclosedFlow := "---\ntype: note\ntitle: [unclosed\n---\n"
	if _, uIssues := ParseAndValidate("bad-flow.md", []byte(unclosedFlow)); len(uIssues) != 1 || !strings.Contains(uIssues[0].Message, "invalid YAML") {
		t.Fatalf("expected YAML syntax error for unclosed flow, got %v", uIssues)
	}

	_, missingIssues := ParseAndValidate("empty-fm.md", []byte("---\n---\n"))
	if len(missingIssues) != 5 {
		t.Fatalf("expected 5 missing field issues, got %d: %v", len(missingIssues), missingIssues)
	}
}

func TestBackfillSeedFrontmatter(t *testing.T) {
	mtime := time.Date(2026, 11, 15, 10, 30, 0, 0, time.UTC)

	// plain-style-like: missing title, status, updated
	plain := "---\r\ntype: Skill\r\nname: plain-style\r\ndescription: Natural replies.\r\n---\r\n\r\n# Plain style\r\n\r\nBody\r\n"
	out, changed := BackfillSeedFrontmatter([]byte(plain), "plain-style", mtime)
	if !changed {
		t.Fatal("expected plain-style backfill to modify content")
	}
	if !strings.Contains(string(out), "\r\n") {
		t.Fatal("expected CRLF line endings to be preserved")
	}
	doc, issues := ParseAndValidate("skills/plain-style/SKILL.md", out)
	if len(issues) != 0 {
		t.Fatalf("backfilled plain-style failed validation: %v\n%s", issues, string(out))
	}
	if doc.Title != "Plain style" || doc.Status != "active" || doc.Updated != "2026-11-15T10:30:00Z" {
		t.Fatalf("unexpected backfilled doc: %+v", doc)
	}

	// grilling-like: has title, missing status and updated
	grilling := "---\ntype: Skill\nname: grilling\ntitle: Grilling — Alignment\ndescription: >-\n  Stress-tests plans.\ntags: [planning]\n---\n\n# Grilling\n"
	out2, changed2 := BackfillSeedFrontmatter([]byte(grilling), "grilling", mtime)
	if !changed2 {
		t.Fatal("expected grilling backfill to modify content")
	}
	if strings.Contains(string(out2), "\r\n") {
		t.Fatal("expected LF line endings to be preserved")
	}
	doc2, issues2 := ParseAndValidate("skills/grilling/SKILL.md", out2)
	if len(issues2) != 0 {
		t.Fatalf("backfilled grilling failed validation: %v\n%s", issues2, string(out2))
	}
	if doc2.Title != "Grilling — Alignment" || doc2.Status != "active" {
		t.Fatalf("unexpected doc2: %+v", doc2)
	}

	// Already valid: no-op
	if out3, changed3 := BackfillSeedFrontmatter(out2, "grilling", mtime); changed3 || string(out3) != string(out2) {
		t.Fatalf("expected already-valid doc to be a no-op (changed=%v)", changed3)
	}
}
