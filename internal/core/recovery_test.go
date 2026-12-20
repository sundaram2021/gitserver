package core

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"testing"
)

// Exit immediately at different points in an update. This deliberately runs
// in another process so no deferred cleanup or unlock runs in the writer.
func TestWorktreeCrashWriter(t *testing.T) {
	step := os.Getenv("GITSERVER_TEST_CRASH_STEP")
	if step == "" {
		return
	}
	_, err := LockWrites()
	must(t, err)
	_, _, current, err := currentCommit()
	must(t, err)
	next, err := readCommit(tip(t, "topic"))
	must(t, err)
	stage, err := os.MkdirTemp(store, "worktree-")
	must(t, err)
	updates, err := worktreePlan(current.Files, next.Files, stage)
	must(t, err)
	must(t, startTransaction(stage, headPath, headPrefix+"topic", updates))
	if step == "moved" {
		must(t, os.Rename(updates[0].name, updates[0].backup))
		os.Exit(42)
	}
	for i := range updates {
		must(t, updates[i].install())
	}
	if step == "published" {
		must(t, replace(headPath, []byte(headPrefix+"topic")))
	}
	os.Exit(42)
}

func TestRecoverWorktreeAfterProcessExit(t *testing.T) {
	switch runtime.GOOS {
	case "linux", "darwin", "dragonfly", "freebsd", "netbsd", "openbsd":
	default:
		t.Skip("flock required for automatic lock release")
	}
	for _, step := range []string{"moved", "installed", "published", "local-edit", "unrelated-replacement"} {
		t.Run(step, func(t *testing.T) {
			setupTestRepo(t)
			write(t, "a", "before")
			write(t, "b", "deleted")
			must(t, AddFile([]string{"a", "b"}))
			must(t, CommitChanges([]string{"base"}))
			must(t, CreateBranch("topic"))
			must(t, Checkout("topic", true))
			write(t, "a", "after")
			write(t, "c", "new")
			must(t, Remove([]string{"b"}))
			must(t, os.Remove("b"))
			must(t, AddFile([]string{"a", "c"}))
			must(t, CommitChanges([]string{"topic"}))
			must(t, Checkout("main", true))
			exe, err := os.Executable()
			must(t, err)
			writer := exec.Command(exe, "-test.run=^TestWorktreeCrashWriter$")
			writer.Env = append(os.Environ(), "GITSERVER_TEST_CRASH_STEP="+step)
			out, err := writer.CombinedOutput()
			if exit, ok := err.(*exec.ExitError); !ok || exit.ExitCode() != 42 {
				t.Fatalf("interruption failed: %v: %s", err, out)
			}
			if release, err := LockWrites(); err == nil {
				release()
				t.Fatal("writer bypassed recovery")
			}
			if step == "local-edit" || step == "unrelated-replacement" {
				data := "manual draft"
				if step == "unrelated-replacement" {
					must(t, os.Remove("c"))
					data = "new"
				}
				write(t, "c", data)
				if RecoverWorktree() == nil || read(t, "c") != data || read(t, "a") != "after" {
					t.Fatal("recovery changed files despite a local edit")
				}
				must(t, os.Rename("c", "preserved"))
			}
			must(t, RecoverWorktree())
			must(t, RecoverWorktree())
			if step == "published" {
				if read(t, "a") != "after" || read(t, "c") != "new" || read(t, headPath) != headPrefix+"topic" {
					t.Fatal("rolled back a published update")
				}
				if _, err := os.Stat("b"); !os.IsNotExist(err) {
					t.Fatal("deletion lost")
				}
			} else {
				if read(t, "a") != "before" || read(t, "b") != "deleted" || read(t, headPath) != headPrefix+"main" {
					t.Fatal("failed to restore original files")
				}
				if _, err := os.Stat("c"); !os.IsNotExist(err) {
					t.Fatal("addition survived recovery")
				}
			}
			if names, err := filepath.Glob(store + "/worktree-*"); err != nil || len(names) != 0 {
				t.Fatal("staging files left behind", names, err)
			}
			release, err := LockWrites()
			must(t, err)
			defer release()
			if other, err := LockWrites(); err == nil {
				other()
				t.Fatal("multiple simultaneous writers")
			}
		})
	}
}
