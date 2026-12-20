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
		f, err := os.Create(*cpuprofile)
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
		f, err := os.Create(*memprofile)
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
		return fmt.Errorf("usage: mygitserver <init|add|commit|branch|checkout|merge|log|rebase|status|diff>")
	}
	switch args[0] {
	case "init":
		return core.InitializeRepository()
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
		switch len(args) {
		case 1:
			return core.ListBranches()
		case 2:
			return core.CreateBranch(args[1])
		default:
			return fmt.Errorf("usage: mygitserver branch [name]")
		}
	case "checkout":
		if len(args) != 2 {
			return fmt.Errorf("usage: mygitserver checkout <branch>")
		}
		return core.SwitchBranch(args[1])
	case "merge":
		if len(args) != 2 {
			return fmt.Errorf("usage: mygitserver merge <branch>")
		}
		return core.MergeBranch(args[1])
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
