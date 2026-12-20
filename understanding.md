# Understanding: Minimal Local Knowledge Vault (`operon`, Go v1)

This document captures the agent-operator Go v1 design for `operon` (`github.com/abrez-rizvi/operon-cli`).

---

## 1. Core Premise (Agent as Sole Operator)

Build a small, local-only single Go binary (`operon`) that gives a coding agent **native filesystem read/write access** to a central personal knowledgebase and per-repo project notes — instead of wrapping reads and writes behind custom CLI tools or an MCP server.

The **human never runs commands directly**: the user asks their coding agent to install `operon`, hands over any initial docs/skills folder for the agent to import natively, and lets the agent read/write notes during normal work.

The binary only has **3 jobs**:

1. **Mount / unmount** the vault into `<repo>/.operon/` using OS directory junctions hidden from Git.
2. **Maintain one compact table of contents** (`_index.md`) so the agent sees what notes exist.
3. **Enforce clean YAML frontmatter (OKF)** whenever a note is written inside `.operon/` or `<vault>/`.

Everything stays normal, writable Markdown on disk.

---

## 2. What Was Purged (Anti-Bloat Guardrails)

| Removed | Why |
| :--- | :--- |
| `_active.md`, `bmatcuk/doublestar/v4`, `git diff`, `git ls-files`, `EMPTY_TREE` | `_index.md` alone is enough. Keeps external dependencies at **1** (`gopkg.in/yaml.v3`). |
| `Stop` hook & `continuationActive` loop guard | No turn-blocking loops. Errors surface immediately via `PostToolUse`. |
| Per-repo `AGENTS.md` / `GEMINI.md` patching & per-repo `.agents/hooks.json` | Replaced by global `~/.gemini/config/hooks.json` + `SessionStart` context injection. Repos stay untouched except `.operon/` hidden in `.git/info/exclude`. |
| `--seed` & blind mtime frontmatter backfill | The agent copies user-provided files natively, runs `operon check --vault`, and writes real titles/descriptions. |
| `_templates/`, `CONTEXT.md`, forced `project/{knowledge,skills,workflows}` subfolders | `project/` stays freeform Markdown. |
| Permanently out of v1 scope | Multiplayer sync, file watchers (`fsnotify`), daemons, `chmod 0444` locks, `_health.md`, link checkers, MCP/HTTP servers, Convex, TUI menus, code linters. |

---

## 3. Architecture & Filesystem Layout

Working names live as constants in `internal/vault/brand.go`:

- Module: `github.com/abrez-rizvi/operon-cli`
- Binary: `operon`
- Linked repo directory: `.operon/`
- Default central vault: `~/.operon/vault` (`OPERON_VAULT` env override)
- Global hooks file: `~/.gemini/config/hooks.json` (`OPERON_HOOKS_FILE` env override)

### Central Vault (`OPERON_VAULT` or `~/.operon/vault`)

```text
<vault>/
├── _index.md                  # Generated catalog of global shelves
├── knowledge/                 # Personal knowledge (any subfolders allowed)
├── skills/                    # Personal skills (<name>/SKILL.md + optional references/, scripts/, assets/)
├── workflows/                 # Personal workflows (<name>/WORKFLOW.md)
└── projects/
    └── <repo-slug>/
        ├── .gitignore         # Ignores _index.md (ready for future Git sync with zero sync code)
        └── **/*.md            # Freeform project notes (no forced subfolders)
```

### Linked Code Repo View (`<repo>/.operon/`, hidden via `.git/info/exclude`)

```text
<repo>/.operon/
├── _index.md                            # Generated: valid OKF files in project/ then global/ (newest first)
├── project/       ──(Junction)──► <vault>/projects/<repo-slug>/
└── global/                              # Linked per shelf to avoid linking <vault>/projects/ back into the repo
    ├── knowledge/ ──(Junction)──► <vault>/knowledge/
    ├── skills/    ──(Junction)──► <vault>/skills/
    └── workflows/ ──(Junction)──► <vault>/workflows/
```

- **Windows junctions (no Admin / Developer Mode required):** `link_windows.go` uses `cmd /c mklink /J`.
- **Unix symlinks:** `link_unix.go` uses `os.Symlink`.
- **Safe `unlink`:** Always removes only the 4 junctions (`os.Remove`), never recursing into `<vault>/`.

---

## 4. Strict OKF Frontmatter & `_index.md` Contract

Every non-exempt `.md` file under the vault/repo shelves must begin with YAML frontmatter:

```yaml
---
type: knowledge                # Required: non-empty string
title: Short Title             # Required: non-empty string
description: One-line summary  # Required: non-empty string (shown in _index.md)
status: active                 # Required: active | draft | deprecated | superseded
updated: 2026-12-20T18:00:00Z  # Required: valid YYYY-MM-DD or RFC3339 timestamp
tags: [auth, api]              # Optional: string array
trust: verified                # Optional: verified | inferred | unverified
superseded_by: ./new-doc.md    # Optional: relative path string
---
```

- **Line-accurate parsing:** Strip UTF-8 BOM, normalize CRLF, parse with `gopkg.in/yaml.v3` (`yaml.Node`) for exact 1-based `file:line: msg` errors.
- **Self-healing error footer:** Validation errors in CLI and `PostToolUse` append `okf.SchemaHint` so a compacted agent can fix frontmatter in one retry.
- **Exempt files:** `README.md`, `index.md`, `_index.md`, and supporting files under `skills/<name>/{references,scripts,assets}/**`.
- **Quarantine:** Invalid `.md` files are excluded from `_index.md` until fixed.
- **`_index.md` format:** Grouped by `project/` then `global/`, sorted newest-first by `updated`:
  `- [updated] [type] [title](rel/path.md) — description` (append `[status]` when `status != active`).
- **Rewrite guard:** Skip rewriting `_index.md` when content is unchanged so mtimes stay accurate.

---

## 5. CLI Commands (4 Total)

| Command | Behavior |
| :--- | :--- |
| `operon init [--vault <path>] [--no-hooks]` | Creates central vault shelves, builds `<vault>/_index.md`, and merges `"operon"` into `~/.gemini/config/hooks.json` using the binary's absolute path (`os.Executable()`). Prints `binary`, `vault`, `hooks`, `index`. |
| `operon link [repo-slug]` | Auto-creates vault folders if missing, derives `<repo-slug>` from git remote (or dir name), creates `.operon/` and 4 junctions, hides `.operon/` in `.git/info/exclude`, ensures `projects/<repo-slug>/.gitignore` ignores `_index.md`, and builds `_index.md`. Never touches `.agents/`, `AGENTS.md`, or `GEMINI.md`. Prints `repo`, `slug`, `project`, `global`, `index`. |
| `operon unlink` | Safely removes the 4 junctions first, removes `.operon/`, and removes `.operon/` from `.git/info/exclude`. Never deletes vault target files. |
| `operon check [--vault <path>] [--hook]` | **Target resolution:** walk up for `.operon/` → repo mode; inside `<vault>/` or `--vault` → vault mode; elsewhere → exit `2`.<br>**CLI mode:** validates OKF, updates `_index.md`, prints `file:line: msg` + `SchemaHint` to `stderr`, exits `0` / `1` / `2`.<br>**`--hook` mode:** speaks Antigravity strict camelCase JSON on `stdin`/`stdout` (strips leading UTF-8 BOM), reads `cwd` from `stdin`, always exits `0`. |

---

## 6. Global Hooks (`~/.gemini/config/hooks.json`)

Installed once by `operon init` under the `"operon"` key without clobbering sibling hooks. Command uses the absolute binary path and always ends with `--hook` (safe under Windows `cmd /c` even when paths contain spaces):

```json
{
  "operon": {
    "SessionStart": [
      { "type": "command", "command": "\"<abs-path-to-operon>\" check --hook", "timeout": 10 }
    ],
    "PostToolUse": [
      {
        "matcher": "write_file|edit_file|replace_file_content|multi_replace_file_content",
        "hooks": [
          { "type": "command", "command": "\"<abs-path-to-operon>\" check --hook", "timeout": 10 }
        ]
      }
    ]
  }
}
```

- **`SessionStart`:**
  - Linked repo → refreshes `.operon/_index.md` and returns `injectSteps` with brief usage rules + `okf.SchemaHint`.
  - Unlinked workspace → returns `injectSteps` pointing to `"<abs-exe>" link` if the workspace needs vault context or project notes.
- **`PostToolUse`:**
  - Reads edited path from `toolCall.args` (`Path`, `TargetFile`, `path`, `filePath`).
  - Inside `.operon/` → validates repo, updates `.operon/_index.md`.
  - Inside `<vault>/` → validates vault, updates `<vault>/_index.md` (supports direct initial imports).
  - Anywhere else → fast path returns `{}` immediately with zero disk work.
  - Emits `overwriteResult` (with `file:line: msg` errors + `okf.SchemaHint`) **only** when validation fails.

---

## 7. Package Layout

```text
cmd/operon/main.go   # Stdlib flag router (init, link, unlink, check)
internal/okf/        # yaml.Node frontmatter parser, strict validator, SchemaHint
internal/vault/      # brand.go constants, Windows/Unix junctions, .git/info/exclude, init/link/unlink, _index.md
internal/harness/    # Global hooks.json merge/remove, --hook stdin/stdout JSON (SessionStart, PostToolUse)
```

External dependencies: `gopkg.in/yaml.v3` only.
