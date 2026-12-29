package main

import (
	"flag"
	"fmt"
	"os"
	"runtime"
	"runtime/pprof"

	"gitserver/internal/core"
)

var (
	cpuprofile = flag.String("cpuprofile", "", "write CPU profile to file")
	memprofile = flag.String("memprofile", "", "write memory profile to file")
)

const usage = `GitServer · private Git hosting and versioned snapshots

Usage
  mygitserver [profile flags] <command> [options]

Record and inspect
  init                       Create an empty main branch
  add <files...>             Stage bytes or resolve a conflict manually
  rm <files...>              Stage deletions and keep files on disk
  commit -m <message>        Record the staged snapshot
  status | diff | log        Inspect paths and history
  show [--conflict|--base|--ours|--theirs|--merged] <file>
  export <file>              Restore a missing file
  recover                    Recover an interrupted --worktree update
  fsck                       Verify references, history and staged files

Branches and integration
  branch [name]              List or create branches
  checkout [--worktree] <branch>
  merge [--worktree] <branch>|--continue|--abort
  resolve --ours|--theirs <files...>
  rebase --dry-run <branch>
  rebase [--worktree] --apply <branch>

GitServer peers
  serve [--read-only] [host:port]   Serve over mutual TLS
  push <path-or-https-url> [branch]
  pull [--worktree] <path-or-https-url> [branch]

Native Git
  host <config.json>         Serve multiple repositories over HTTPS and optional SSH
  check-config <config.json> Validate hosting configuration and identities
  git-import [--worktree] <git-path> [branch]
  git-export <bare-git-path> [branch]
  git-serve <bare-git-path> [host:port]  Serve Git over mutual TLS (read-only by default)

Use --worktree to apply changed files on disk. Without it only history moves.`

func main() {
	flag.Usage = func() {
		fmt.Fprintln(flag.CommandLine.Output(), usage)
		flag.PrintDefaults()
	}
	flag.Parse()
	args := flag.Args()

	if *cpuprofile != "" {
		f, err := core.CreateProfile(*cpuprofile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "could not create CPU profile: %v\n", err)
			os.Exit(1)
		}
		defer f.Close()
		if err := pprof.StartCPUProfile(f); err != nil {
			fmt.Fprintf(os.Stderr, "could not start CPU profile: %v\n", err)
			os.Exit(1)
		}
		defer pprof.StopCPUProfile()
	}

	if err := run(args); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	if *memprofile != "" {
		f, err := core.CreateProfile(*memprofile)
		if err != nil {
			fmt.Fprintf(os.Stderr, "could not create memory profile: %v\n", err)
			os.Exit(1)
		}
		defer f.Close()
		runtime.GC()
		if err := pprof.WriteHeapProfile(f); err != nil {
			fmt.Fprintf(os.Stderr, "could not write memory profile: %v\n", err)
			os.Exit(1)
		}
	}
}

func run(args []string) error {
	if len(args) == 0 {
		return fmt.Errorf("missing command, run mygitserver --help")
	}
	if args[0] == "help" {
		fmt.Println(usage)
		return nil
	}
	worktree := false
	switch args[0] {
	case "checkout", "merge", "pull", "git-import", "rebase":
		if len(args) > 1 && args[1] == "--worktree" {
			worktree = true
			args = append([]string{args[0]}, args[2:]...)
		}
	}
	if args[0] == "branch" && len(args) == 1 {
		return core.ListBranches()
	}
	if args[0] == "rebase" && len(args) == 3 && args[1] == "--dry-run" && !worktree {
		return core.PreviewRebase(args[2])
	}
	switch args[0] {
	case "add", "rm", "commit", "branch", "checkout", "merge", "resolve", "push", "pull", "git-import", "git-export", "export", "rebase":
		release, err := core.LockWrites()
		if err != nil {
			return err
		}
		defer release()
	}
	switch args[0] {
	case "fsck":
		if len(args) != 1 {
			return fmt.Errorf("usage: mygitserver fsck")
		}
		return core.CheckRepository()
	case "recover":
		if len(args) != 1 {
			return fmt.Errorf("usage: mygitserver recover")
		}
		return core.RecoverWorktree()
	case "init":
		return core.InitializeRepository()
	case "host", "check-config":
		if len(args) != 2 {
			return fmt.Errorf("usage: mygitserver %s <config.json>", args[0])
		}
		return core.Host(args[1], args[0] == "check-config")
	case "git-serve":
		if len(args) < 2 || len(args) > 3 {
			return fmt.Errorf("usage: mygitserver git-serve <bare-git-path> [host:port]")
		}
		addr := "127.0.0.1:9443"
		if len(args) == 3 {
			addr = args[2]
		}
		return core.ServeGit(args[1], addr)
	case "serve":
		readOnly := len(args) > 1 && args[1] == "--read-only"
		if readOnly {
			args = args[1:]
		}
		if len(args) > 2 {
			return fmt.Errorf("usage: mygitserver serve [--read-only] [address:port]")
		}
		addr := "127.0.0.1:8443"
		if len(args) == 2 {
			addr = args[1]
		}
		return core.ServePeer(addr, readOnly)
	case "rm":
		if len(args) < 2 {
			return fmt.Errorf("usage: mygitserver rm <files...>")
		}
		return core.Remove(args[1:])
	case "add":
		if len(args) < 2 {
			return fmt.Errorf("usage: mygitserver add <files...>")
		}
		return core.AddFile(args[1:])
	case "commit":
		if len(args) < 3 || args[1] != "-m" {
			return fmt.Errorf("usage: mygitserver commit -m <message>")
		}
		return core.CommitChanges(args[2:])
	case "branch":
		if len(args) != 2 {
			return fmt.Errorf("usage: mygitserver branch [name]")
		}
		return core.CreateBranch(args[1])
	case "checkout":
		if len(args) != 2 {
			return fmt.Errorf("usage: mygitserver checkout [--worktree] <branch>")
		}
		return core.Checkout(args[1], worktree)
	case "merge":
		if len(args) != 2 {
			return fmt.Errorf("usage: mygitserver merge [--worktree] <branch>|--continue|--abort")
		}
		switch args[1] {
		case "--abort":
			return core.AbortMerge()
		case "--continue":
			return core.FinishMerge(worktree)
		default:
			return core.Merge(args[1], worktree)
		}
	case "resolve":
		if len(args) < 3 || (args[1] != "--ours" && args[1] != "--theirs") {
			return fmt.Errorf("usage: mygitserver resolve --ours|--theirs <files...>")
		}
		return core.Resolve(args[1], args[2:])
	case "show":
		if len(args) != 2 && len(args) != 3 {
			return fmt.Errorf("usage: mygitserver show [--conflict|--base|--ours|--theirs|--merged] <file>")
		}
		var view string
		if len(args) == 3 {
			view = args[1]
		}
		data, err := core.Show(view, args[len(args)-1])
		if err != nil {
			return err
		}
		_, err = os.Stdout.Write(data)
		return err
	case "export":
		if len(args) != 2 {
			return fmt.Errorf("usage: mygitserver export <file>")
		}
		return core.Export(args[1])
	case "git-import", "git-export":
		if len(args) != 2 && len(args) != 3 {
			return fmt.Errorf("usage: mygitserver git-import [--worktree] <git-path> [branch] or git-export <bare-git-path> [branch]")
		}
		var branch string
		if len(args) == 3 {
			branch = args[2]
		}
		if args[0] == "git-import" {
			return core.ImportGit(args[1], branch, worktree)
		}
		return core.ExportGit(args[1], branch)
	case "push", "pull":
		if len(args) != 2 && len(args) != 3 {
			return fmt.Errorf("usage: mygitserver %s <repository-path-or-https-url> [branch]", args[0])
		}
		var branch string
		if len(args) == 3 {
			branch = args[2]
		}
		if args[0] == "push" {
			return core.Push(args[1], branch)
		}
		return core.PullInto(args[1], branch, worktree)
	case "rebase":
		if len(args) != 3 || args[1] != "--apply" {
			return fmt.Errorf("usage: mygitserver rebase --dry-run <branch> or rebase [--worktree] --apply <branch>")
		}
		return core.Rebase(args[2], worktree)
	case "status":
		return core.Status()
	case "log":
		return core.Log()
	case "diff":
		return core.Diff()
	default:
		return fmt.Errorf("unknown command %q", args[0])
	}
}
