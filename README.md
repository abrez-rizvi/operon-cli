# operon

Minimal local filesystem binary that mounts a central Markdown knowledge vault into any repo via `.operon/` junctions (hidden from Git), maintains a single `_index.md`, and enforces strict YAML frontmatter (OKF). Built so coding agents read and write plain files natively — no MCP server, no wrapper tools, no `PATH` setup required.

## Install (for agents)

Requires Go. Installs the binary into `$(go env GOPATH)/bin`:

```sh
go install github.com/abrez-rizvi/operon-cli/cmd/operon@v1
```

Locate the installed binary path with `go env GOPATH` (on Windows: `$(go env GOPATH)\bin\operon.exe`). You do **not** need it on `PATH`: `operon init` registers the absolute executable path in global hooks automatically.

## First-Time Setup

```sh
<path-to-operon> init
```

Creates:
- `~/.operon/vault/{knowledge,skills,workflows,projects}` (override with `--vault <path>` or `OPERON_VAULT`)
- `~/.operon/vault/_index.md`
- Global Antigravity/Gemini hook entry `"operon"` in `~/.gemini/config/hooks.json` (preserving sibling hooks), using the absolute binary path. Pass `--no-hooks` to skip.

Outputs machine-readable `key: value` lines (`binary`, `vault`, `hooks`, `index`).

## Importing Existing User Files

If the user gives you an existing folder of skills, workflows, or notes:

1. Copy them into the matching shelves inside `<vault>/` (`knowledge/`, `skills/<name>/SKILL.md`, `workflows/<name>/WORKFLOW.md`).
2. Run:
   ```sh
   <path-to-operon> check --vault <vault>
   ```
3. Fix any reported `file:line: msg` frontmatter errors using real titles/descriptions (invalid files are quarantined out of `_index.md` until fixed).
4. Re-run `check` until exit code is `0`.

## Linking a Repository

Run inside a repository (creates vault directories automatically if `init` was skipped):

```sh
<path-to-operon> link [repo-slug]
```

Mounts `<repo>/.operon/` (hidden via `.git/info/exclude`, leaving `git status` clean and never touching `.agents/`, `AGENTS.md`, or `GEMINI.md`):

- `.operon/_index.md` — generated table of contents (`project/` then `global/`, newest-first)
- `.operon/project/` → `<vault>/projects/<repo-slug>/` (freeform Markdown)
- `.operon/global/{knowledge,skills,workflows}` → `<vault>/{knowledge,skills,workflows}`

## Commands

| Command | Purpose |
| :--- | :--- |
| `operon init [--vault <path>] [--no-hooks]` | Create central vault and register global `~/.gemini/config/hooks.json`. |
| `operon link [--vault <path>] [repo-slug]` | Mount vault into `<repo>/.operon/` and build `_index.md`. Idempotent. |
| `operon unlink` | Remove `<repo>/.operon/` junctions and exclude entry. Never deletes vault files. |
| `operon check [--vault <path>] [--hook]` | Validate OKF frontmatter and update `_index.md` (`0` clean, `1` errors, `2` env error). `--hook` speaks Antigravity camelCase JSON on `stdin`/`stdout`. |

## OKF Frontmatter Schema

Every non-exempt `.md` file under `knowledge/`, `skills/`, `workflows/`, or `project/` must start with YAML frontmatter:

```yaml
---
type: knowledge                # required: non-empty string
title: Short Title             # required: non-empty string
description: One-line summary  # required: non-empty string
status: active                 # required: active | draft | deprecated | superseded
updated: 2026-12-20T18:00:00Z  # required: YYYY-MM-DD or RFC3339
tags: [auth, api]              # optional: list of non-empty strings
trust: verified                # optional: verified | inferred | unverified
superseded_by: ./new-doc.md    # optional: non-empty string
---
```

**Exempt files:** `README.md`, `index.md`, `_index.md`, and supporting files under `skills/<name>/{references,scripts,assets}/**`.

## Hooks Behavior

Installed globally in `~/.gemini/config/hooks.json`:
- **`SessionStart`:** In a linked repo, refreshes `.operon/_index.md` and injects brief vault usage + schema instructions. In an unlinked workspace, injects a 1-line pointer with the absolute `<operon> link` command.
- **`PostToolUse`:** Fast-path no-op (`{}`) for normal code edits. Only validates when the edited file is inside `.operon/` or `<vault>/`, returning `overwriteResult` with exact `file:line: msg` errors and the required schema hint when invalid.
