package main

import (
	"flag"
	"fmt"
	"gitserver/internal/core"
	"os"
	"runtime"
	"runtime/pprof"
)

var (
	cpuprofile = flag.String("cpuprofile", "", "write CPU profile to file")
	memprofile = flag.String("memprofile", "", "write memory profile to file")
)

func main() {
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
		return fmt.Errorf("usage: mygitserver <init|add|rm|serve|commit|branch|checkout|merge|resolve|show|export|push|pull|log|rebase|status|diff>")
	}
	worktree := len(args) > 1 && args[1] == "--worktree" && (args[0] == "checkout" || args[0] == "merge" || args[0] == "pull")
	if worktree {
		args = append([]string{args[0]}, args[2:]...)
	}
	switch args[0] {
	case "branch":
		if len(args) == 1 {
			return core.ListBranches()
		}
		fallthrough
	case "add", "rm", "commit", "checkout", "merge", "resolve", "push", "pull", "export":
		release, err := core.LockWrites()
		if err != nil {
			return err
		}
		defer release()
	}
	switch args[0] {
	case "init":
		return core.InitializeRepository()
	case "serve":
		if len(args) > 2 {
			return fmt.Errorf("usage: mygitserver serve [address:port]")
		}
		addr := "127.0.0.1:8443"
		if len(args) == 2 {
			addr = args[1]
		}
		return core.Serve(addr)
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
		if len(args) != 3 || args[1] != "--dry-run" {
			return fmt.Errorf("only a preview is available: mygitserver rebase --dry-run <branch>")
		}
		return core.PreviewRebase(args[2])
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
