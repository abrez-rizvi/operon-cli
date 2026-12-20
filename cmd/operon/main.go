package main

import (
	"flag"
	"fmt"
	"io"
	"os"

	"operon/internal/harness"
	"operon/internal/vault"
)

func main() {
	os.Exit(run(os.Args[1:], os.Stdin, os.Stdout, os.Stderr))
}

func run(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	if len(args) == 0 {
		printUsage(stderr)
		return 2
	}

	switch args[0] {
	case "init":
		return runInit(args[1:], stdout, stderr)
	case "link":
		return runLink(args[1:], stdout, stderr)
	case "unlink":
		return runUnlink(args[1:], stdout, stderr)
	case "check":
		return runCheck(args[1:], stdin, stdout, stderr)
	case "-h", "--help", "help":
		printUsage(stdout)
		return 0
	default:
		fmt.Fprintf(stderr, "unknown command %q\n\n", args[0])
		printUsage(stderr)
		return 2
	}
}

func printUsage(w io.Writer) {
	fmt.Fprintf(w, `Usage: %s <command> [flags]

Commands:
  init [--vault <path>] [--seed <dir>]   Create central vault (optionally seed skills/workflows)
  link [--vault <path>] [repo-slug]      Link current repo to central vault via %s/
  unlink                                 Remove %s/ junctions and hooks without touching vault files
  check [--vault <path>] [--hook]        Validate OKF frontmatter and update %s
`, vault.BinaryName, vault.RepoDirName, vault.RepoDirName, vault.IndexFileName)
}

func runInit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	flagVault := fs.String("vault", "", "Central vault path (overrides OPERON_VAULT)")
	flagSeed := fs.String("seed", "", "Seed directory containing skills/, workflows/, or knowledge/")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "init accepts no positional arguments\n")
		return 2
	}

	vp, err := vault.ResolveVaultPath(*flagVault)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	res, err := vault.Init(vp, *flagSeed)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}

	fmt.Fprintf(stdout, "Initialized vault: %s\n", res.VaultPath)
	if *flagSeed != "" {
		fmt.Fprintf(stdout, "Seeded %d file(s) (%d backfilled)\n", res.SeededFiles, res.Backfilled)
	}
	fmt.Fprintf(stdout, "Indexed %d valid doc(s) -> %s\n", res.Check.ValidCount, res.Check.IndexPath)
	if len(res.Check.Issues) > 0 {
		for _, iss := range res.Check.Issues {
			fmt.Fprintln(stderr, iss.String())
		}
		return 1
	}
	return 0
}

func runLink(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("link", flag.ContinueOnError)
	fs.SetOutput(stderr)
	flagVault := fs.String("vault", "", "Central vault path (overrides OPERON_VAULT)")
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() > 1 {
		fmt.Fprintf(stderr, "link accepts at most one [repo-slug] argument\n")
		return 2
	}
	slugArg := ""
	if fs.NArg() == 1 {
		slugArg = fs.Arg(0)
	}

	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	vp, err := vault.ResolveVaultPath(*flagVault)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	res, err := vault.Link(cwd, vp, slugArg)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	if err := harness.InstallHooks(res.RepoRoot); err != nil {
		fmt.Fprintf(stderr, "error installing hooks: %v\n", err)
		return 2
	}

	fmt.Fprintf(stdout, "Linked %s -> %s (slug: %s)\n", res.RepoRoot, res.ProjectDir, res.Slug)
	fmt.Fprintf(stdout, "Indexed %d valid doc(s) -> %s\n", res.Check.ValidCount, res.Check.IndexPath)
	for _, iss := range res.Check.Issues {
		fmt.Fprintln(stderr, iss.String())
	}
	return 0
}

func runUnlink(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("unlink", flag.ContinueOnError)
	fs.SetOutput(stderr)
	if err := fs.Parse(args); err != nil {
		return 2
	}
	if fs.NArg() != 0 {
		fmt.Fprintf(stderr, "unlink accepts no arguments\n")
		return 2
	}

	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	repoRoot, ok := vault.FindLinkedRepo(cwd)
	if !ok {
		fmt.Fprintf(stderr, "error: no linked %s directory found from %s\n", vault.RepoDirName, cwd)
		return 2
	}
	if err := harness.RemoveHooks(repoRoot); err != nil {
		fmt.Fprintf(stderr, "error removing hooks: %v\n", err)
		return 2
	}
	if _, err := vault.Unlink(repoRoot); err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}

	fmt.Fprintf(stdout, "Unlinked %s (vault files untouched)\n", repoRoot)
	return 0
}

func runCheck(args []string, stdin io.Reader, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("check", flag.ContinueOnError)
	fs.SetOutput(stderr)
	flagVault := fs.String("vault", "", "Central vault path (overrides OPERON_VAULT)")
	flagHook := fs.Bool("hook", false, "Run in Antigravity hook JSON mode")
	if err := fs.Parse(args); err != nil {
		if *flagHook {
			_, _ = io.WriteString(stdout, "{}\n")
			return 0
		}
		return 2
	}
	if *flagHook {
		_ = harness.RunHook(stdin, stdout)
		return 0
	}

	cwd, err := os.Getwd()
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}
	kind, target, err := vault.ResolveCheckTarget(cwd, *flagVault)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}

	var res vault.CheckResult
	if kind == vault.TargetRepo {
		res, err = vault.CheckRepo(target)
	} else {
		res, err = vault.CheckVault(target)
	}
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}

	if len(res.Issues) > 0 {
		for _, iss := range res.Issues {
			fmt.Fprintln(stderr, iss.String())
		}
		return 1
	}
	fmt.Fprintf(stdout, "OK: %d valid doc(s)\n", res.ValidCount)
	return 0
}
