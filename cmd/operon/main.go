package main

import (
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"

	"github.com/abrez-rizvi/operon-cli/internal/harness"
	"github.com/abrez-rizvi/operon-cli/internal/okf"
	"github.com/abrez-rizvi/operon-cli/internal/vault"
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
  init [--vault <path>] [--no-hooks]     Create central vault and install global hooks
  link [--vault <path>] [repo-slug]      Link current repo to central vault via %s/
  unlink                                 Remove %s/ junctions without touching vault files
  check [--vault <path>] [--hook]        Validate OKF frontmatter and update %s
`, vault.BinaryName, vault.RepoDirName, vault.RepoDirName, vault.IndexFileName)
}

func runInit(args []string, stdout, stderr io.Writer) int {
	fs := flag.NewFlagSet("init", flag.ContinueOnError)
	fs.SetOutput(stderr)
	flagVault := fs.String("vault", "", "Central vault path (overrides OPERON_VAULT)")
	flagNoHooks := fs.Bool("no-hooks", false, "Skip installing global Antigravity hooks")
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
	res, err := vault.Init(vp)
	if err != nil {
		fmt.Fprintf(stderr, "error: %v\n", err)
		return 2
	}

	exePath, exeErr := os.Executable()
	if exeErr != nil || exePath == "" {
		exePath = vault.BinaryName
	}

	fmt.Fprintf(stdout, "binary: %s\n", exePath)
	fmt.Fprintf(stdout, "vault: %s\n", res.VaultPath)
	if !*flagNoHooks {
		hooksPath, err := harness.InstallGlobalHooks(exePath, *flagVault)
		if err != nil {
			fmt.Fprintf(stderr, "error installing global hooks: %v\n", err)
			return 2
		}
		fmt.Fprintf(stdout, "hooks: %s\n", hooksPath)
	}
	fmt.Fprintf(stdout, "index: %s\n", res.Check.IndexPath)

	if len(res.Check.Issues) > 0 {
		for _, iss := range res.Check.Issues {
			fmt.Fprintln(stderr, iss.String())
		}
		fmt.Fprintln(stderr, okf.SchemaHint)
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

	opDir := filepath.Join(res.RepoRoot, vault.RepoDirName)
	fmt.Fprintf(stdout, "repo: %s\n", res.RepoRoot)
	fmt.Fprintf(stdout, "slug: %s\n", res.Slug)
	fmt.Fprintf(stdout, "project: %s\n", filepath.Join(opDir, vault.ProjectDirName))
	fmt.Fprintf(stdout, "global: %s\n", filepath.Join(opDir, vault.GlobalDirName))
	fmt.Fprintf(stdout, "index: %s\n", res.Check.IndexPath)
	if len(res.Check.Issues) > 0 {
		for _, iss := range res.Check.Issues {
			fmt.Fprintln(stderr, iss.String())
		}
		fmt.Fprintln(stderr, okf.SchemaHint)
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
	repoRoot, err := vault.Unlink(cwd)
	if err != nil {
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
		_ = harness.RunHook(stdin, stdout, *flagVault)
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
		fmt.Fprintln(stderr, okf.SchemaHint)
		return 1
	}
	fmt.Fprintf(stdout, "OK: %d valid doc(s) (%s)\n", res.ValidCount, res.IndexPath)
	return 0
}
