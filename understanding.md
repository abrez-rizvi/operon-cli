# Understanding: Minimal Local Knowledge Vault (`operon`, Go v1)

This document captures what you actually want and the purged, practical v1 design that replaces the earlier overcomplicated handoff.

---

## 1. What You Want (Core Premise)

Build a small, local-only single Go binary (`operon`) that gives your coding agent **native filesystem read/write access** to your central personal knowledgebase and per-repo project notes — instead of wrapping reads and writes behind custom CLI tools or an MCP server.

The agent already reads and writes plain files better than any wrapper. So the binary only has **3 jobs**:

1. **Mount / unmount** your vault into `<repo>/.operon/` using OS directory junctions hidden from Git.
2. **Maintain one compact table of contents** (`_index.md`) so the agent can see what notes exist.
3. **Enforce clean YAML frontmatter (OKF)** whenever a note is written inside `.operon/`.

Everything stays normal, writable Markdown on disk.

---

## 2. What Was Purged (Anti-Bloat Guardrails)

| Removed from Earlier Design | Why It Was Cut |
| :--- | :--- |
| `_active.md`, `bmatcuk/doublestar/v4`, `git diff`, `git ls-files`, `EMPTY_TREE`, ignored-path filters | `_index.md` alone is enough; removes all glob matching and git-diff plumbing. Cuts external dependencies from **2 → 1** (`gopkg.in/yaml.v3`). |
| `Stop` hook & `continuationActive` loop guard | No turn-blocking loops. Errors surface immediately on `.operon/` writes via `PostToolUse`. |
| Per-repo `AGENTS.md` / `GEMINI.md` patching, HTML markers, CRLF upsert/remove | No modifying repo instruction files on `link`/`unlink`. Replaced by one global instruction in `~/.gemini/GEMINI.md`. |
| `_templates/`, `CONTEXT.md`, forced `project/{knowledge,skills,workflows}` subfolders, `_templates/` junction | `project/` stays freeform Markdown so you can organize project notes however you want. |
| Permanently out of v1 scope | Multiplayer sync, file watchers (`fsnotify`), background daemons, `chmod 0444` locks, `_health.md`, Markdown link checkers, MCP/HTTP servers, Convex, TUI menus, and code linters. |

---

## 3. Locked Architecture & Filesystem Layout

Working names live as constants in one file (`brand.go`) so renaming later is a single-file edit:

- Binary: `operon`
- Linked repo directory: `.operon/`
- Default central vault: `~/.operon/vault` (`OPERON_VAULT` env override)

### Central Vault (`OPERON_VAULT` or `~/.operon/vault`)

```text
<vault>/
├── _index.md                  # Generated catalog of global shelves
├── knowledge/                 # Personal knowledge (any subfolders allowed)
├── skills/                    # Personal skills (<name>/SKILL.md + optional references/, scripts/, assets/)
├── workflows/                 # Personal workflows (<name>/WORKFLOW.md)
└── projects/
    └── <repo-slug>/
        ├── .gitignore         # Ignores _index.md (keeps layout ready for future Git sync with zero sync code)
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

- **Windows junctions (no Admin / Developer Mode required):** `link_windows.go` creates NTFS directory junctions (`cmd /c mklink /J <link> <absTarget>` or Win32 `FSCTL_SET_REPARSE_POINT`).
- **Unix symlinks:** `link_unix.go` uses `os.Symlink`.
- **Safe `unlink`:** Always removes only the 4 junctions (`os.Remove`), never recursing into `<vault>/` targets.

---

## 4. Strict OKF Frontmatter & `_index.md` Contract

Every non-exempt `.md` file under the vault/repo shelves must begin with YAML frontmatter:

```yaml
---
type: knowledge                # Required: non-empty string (e.g. knowledge, skill, workflow, invariant, decision)
title: Short Title             # Required: non-empty string
description: One-line summary  # Required: non-empty string (shown in _index.md)
status: active                 # Required: active | draft | deprecated | superseded
updated: 2026-12-20T18:00:00Z  # Required: valid YYYY-MM-DD or RFC3339 timestamp
tags: [auth, api]              # Optional: string array
trust: verified                # Optional: verified | inferred | unverified
superseded_by: ./new-doc.md    # Optional: relative path string
---
```

- **Line-accurate parsing:** Strip UTF-8 BOM, normalize CRLF, and parse with `gopkg.in/yaml.v3` (`yaml.Node`) so errors report exact 1-based `file:line: msg`.
- **Exempt files:** `README.md`, `index.md`, `_index.md`, and supporting files under `skills/<name>/{references,scripts,assets}/**`.
- **Quarantine:** Invalid `.md` files are excluded from `_index.md` until fixed.
- **`_index.md` format:** Lists all valid OKF files grouped by `project/` then `global/`, sorted newest-first by `updated`:
  `- [updated] [type] [title](rel/path.md) — description` (append `[deprecated]` or `[superseded]` when `status != active`).
- **Rewrite guard:** Compare rendered entries (ignoring any header timestamp) with the existing `_index.md` on disk and skip rewriting when unchanged so file mtimes stay accurate.

---

## 5. CLI Commands (4 Total)

| Command | Behavior |
| :--- | :--- |
| `operon init [--vault <path>] [--seed <dir>]` | Creates central vault folders (`knowledge/`, `skills/`, `workflows/`, `projects/`). When `--seed` is given (e.g. `D:\MAIN\operon`), copies skills/workflows while backfilling missing `status: active` and `updated` (file mtime in RFC3339 UTC). Builds `<vault>/_index.md`. |
| `operon link [repo-slug]` | Derives `<repo-slug>` from git remote (or directory name) if omitted. Creates `.operon/` and the 4 junctions, adds `.operon/` (and `.agents/hooks.json` if untracked) to `.git/info/exclude`, merges the `"operon"` entry into `.agents/hooks.json`, ensures `projects/<repo-slug>/.gitignore` ignores `_index.md`, and runs `check`. Never touches `AGENTS.md` or `GEMINI.md`. |
| `operon unlink` | Safely removes the 4 junctions first (never deletes vault target files), removes `.operon/`, cleans operon entries from `.git/info/exclude`, and removes the `"operon"` entry from `.agents/hooks.json` (deleting the file if it becomes empty). |
| `operon check [--vault <path>] [--hook]` | **Target resolution:** walk up for `.operon/` → repo mode; inside `<vault>/` or `--vault` passed → vault mode; elsewhere → exit `2`.<br>**CLI mode:** validates OKF, updates `_index.md`, prints `file:line: msg` to `stderr`, exits `0` (pass), `1` (violations), or `2` (env error).<br>**`--hook` mode:** speaks Antigravity strict camelCase JSON on `stdin`/`stdout`, reads `cwd` from `stdin` (the hook process runs inside `.agents/`), and always exits `0`. |

---

## 6. Agent Integration (1 Global Rule + 2 Hooks)

### One-Time Global Instruction (`~/.gemini/GEMINI.md`)

Paste once globally instead of patching every repository:

```markdown
## Knowledge Vault (.operon)
- If `.operon/` exists in the workspace, read `.operon/_index.md` for relevant project and global context.
- Write project-specific notes freely under `.operon/project/`; only edit `.operon/global/` when explicitly asked.
- Every non-exempt `.md` file in `.operon/` must start with YAML frontmatter containing: `type`, `title`, `description`, `status` (`active|draft|deprecated|superseded`), and `updated` (`YYYY-MM-DD` or RFC3339).
- Optional fields: `tags`, `trust` (`verified|inferred|unverified`), `superseded_by`.
```

### Antigravity / Gemini Hooks (`.agents/hooks.json`)

Merged under the `"operon"` key without clobbering other hooks. Invokes `operon check --hook` from `PATH`. Hidden via `.git/info/exclude` if untracked.

```json
{
  "operon": {
    "SessionStart": [
      { "type": "command", "command": "operon check --hook", "timeout": 10 }
    ],
    "PostToolUse": [
      {
        "matcher": "write_file|edit_file|replace_file_content|multi_replace_file_content",
        "hooks": [
          { "type": "command", "command": "operon check --hook", "timeout": 10 }
        ]
      }
    ]
  }
}
```

- **`SessionStart`:** Rebuilds `_index.md`, emits `{}`.
- **`PostToolUse` (fast path):** Reads the edited path from `toolCall.args` (checks `Path`, `TargetFile`, `path`, `filePath`).
  - If the edited file is **not** inside `<cwd>/.operon/`, emits `{}` immediately with zero disk work.
  - If it **is** inside `<cwd>/.operon/`, validates OKF, rebuilds `_index.md`, and emits `{"overwriteResult": "OKF validation failed:\n<file:line: msg>"}` **only** when validation fails (otherwise `{}`).
- **Strict protojson rule:** Output uses camelCase keys only, with no unknown keys, and `--hook` always exits `0` (Antigravity fails open on unknown keys or non-zero exits).

---

## 7. Implementation Structure, References & Verification

### Go Module Layout (4 Packages, 1 External Dependency)

```text
cmd/operon/main.go   # Stdlib flag router (init, link, unlink, check)
internal/okf/        # yaml.Node frontmatter parser, timestamp & schema validator, seed backfill
internal/vault/      # brand.go constants, Windows/Unix junctions, .git/info/exclude, init/link/unlink, _index.md
internal/harness/    # .agents/hooks.json merge/remove, --hook stdin/stdout JSON (SessionStart, PostToolUse)
```

- **External dependency:** `gopkg.in/yaml.v3` only. Everything else uses Go stdlib.
- **Local Go toolchain:** Go `1.27.5` at `C:\Program Files\Go\bin\go.exe`.

### Read-Only References

- `D:\New projects\operon` — scavenge only small helper logic:
  - `src/core/frontmatter.ts` → UTF-8 BOM strip, CRLF handling, 1-based line numbers.
  - `src/core/git.ts` → `normalizeRemote` (for default repo slug) and `.git/info/exclude` management.
  - `src/tools/okf-validator.ts` → `isSupporting` (`references/`, `scripts/`, `assets/`).
- `D:\MAIN\operon` — initial personal skills/workflows to pass via `--seed`.

### Verification Checklist

1. `go test -race ./...` covering:
   - BOM/CRLF stripping and exact 1-based `file:line: msg` errors.
   - Strict `updated` parsing (`YYYY-MM-DD` and RFC3339) and newest-first sorting.
   - Exempt/supporting files and quarantine exclusion from `_index.md`.
   - Rewrite guard (unchanged entries keep existing `_index.md` mtime).
   - Seed backfill (`status: active` and `updated` from mtime when missing).
   - Windows junction creation and safe `unlink` (vault target files remain intact).
   - `.agents/hooks.json` merge/remove (preserves sibling hooks) and `--hook` JSON I/O (`SessionStart`, `PostToolUse` fast-path skip outside `.operon/`, `PostToolUse` `overwriteResult` only on invalid `.operon/` edits).
2. End-to-end check:
   - `operon init --seed D:\MAIN\operon` → `operon link` → write valid and invalid `.md` inside `.operon/project/` → confirm `operon check` exits `1` and omits the invalid file from `_index.md` → fix it and confirm exit `0` + entry appears in `_index.md` → verify `PostToolUse` fast path emits `{}` for a normal repo file and reports errors for an invalid `.operon/` file → `operon unlink` leaves the repo clean and the vault untouched.
