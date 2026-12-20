package core

import (
	"os"
	"path/filepath"
	"testing"
)

func must(t *testing.T, err error) {
	t.Helper()
	if err != nil {
		t.Fatal(err)
	}
}

// These tests run serially. Never clean up a developer's real working directory.
func tempWorkingDir(t *testing.T) {
	t.Helper()
	original, err := os.Getwd()
	must(t, err)
	must(t, os.Chdir(t.TempDir()))
	t.Cleanup(func() { must(t, os.Chdir(original)) })
}

func setupTestRepo(t *testing.T) {
	t.Helper()
	tempWorkingDir(t)
	must(t, InitializeRepository())
}

func write(t *testing.T, name, contents string) {
	t.Helper()
	must(t, os.WriteFile(name, []byte(contents), 0644))
}

func read(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile(name)
	must(t, err)
	return string(data)
}

func tip(t *testing.T, branch string) string {
	t.Helper()
	id, err := branchTip(branch)
	must(t, err)
	if id == "" {
		t.Fatalf("%s has no commit", branch)
	}
	return id
}

func record(t *testing.T, message string) {
	t.Helper()
	write(t, "a", message)
	must(t, AddFile([]string{"a"}))
	must(t, CommitChanges([]string{message}))
}

func TestCommitSnapshotAndStorageIsolation(t *testing.T) {
	setupTestRepo(t)
	must(t, os.MkdirAll(".git/objects", 0755))
	write(t, ".git/HEAD", "real Git state")
	write(t, "a", "original")
	must(t, AddFile([]string{"a"}))
	write(t, "a", "edited after add")
	must(t, CommitChanges([]string{"first"}))
	first := tip(t, "main")

	write(t, "b", "second file")
	must(t, AddFile([]string{"b"}))
	must(t, CommitChanges([]string{"second"}))
	_, _, head, err := currentCommit()
	must(t, err)
	if head.Parent != first || head.Message != "second" || len(head.Files) != 2 {
		t.Fatalf("unexpected snapshot: %+v", head)
	}
	if got := read(t, filepath.Join(objects, head.Files["a"])); got != "original" {
		t.Fatalf("expected version captured at add, got %q", got)
	}
	pending, err := readIndex()
	must(t, err)
	if len(pending) != 0 || CommitChanges([]string{"empty"}) == nil {
		t.Fatal("expected clean staging area after commit")
	}
	if read(t, headPath) != headPrefix+"main" || read(t, ".git/HEAD") != "real Git state" {
		t.Fatal("commit overwrote a HEAD")
	}
	entries, err := os.ReadDir(".git/objects")
	must(t, err)
	if len(entries) > 0 {
		t.Fatal("found new objects under .git")
	}
	last := tip(t, "main")
	if InitializeRepository() == nil || tip(t, "main") != last {
		t.Fatal("init should preserve existing repositories")
	}
}

func TestFastForwardAndDivergence(t *testing.T) {
	setupTestRepo(t)
	record(t, "base")
	base := tip(t, "main")
	must(t, CreateBranch("topic"))
	if tip(t, "topic") != base {
		t.Fatal("branch did not start at main")
	}
	must(t, SwitchBranch("topic"))
	record(t, "one")
	record(t, "two")
	source := tip(t, "topic")
	if tip(t, "main") != base {
		t.Fatal("commits advanced the wrong branch")
	}
	must(t, SwitchBranch("main"))
	write(t, "a", "local edits")
	must(t, MergeBranch("topic"))
	must(t, MergeBranch("topic"))
	if tip(t, "main") != source || read(t, "a") != "local edits" {
		t.Fatal("expected only the branch tip to advance")
	}
	entries, err := history("main")
	must(t, err)
	if len(entries) != 3 || entries[0].Message != "two" || entries[2].ID != base {
		t.Fatalf("unexpected log: %+v", entries)
	}

	record(t, "main only")
	mainTip := tip(t, "main")
	must(t, MergeBranch("topic")) // Incoming tip is already an ancestor.
	if tip(t, "main") != mainTip {
		t.Fatal("merge moved main backwards")
	}
	must(t, SwitchBranch("topic"))
	record(t, "topic only")
	other := tip(t, "topic")
	must(t, PreviewRebase("main"))
	if MergeBranch("main") == nil {
		t.Fatal("divergent merge should fail")
	}
	if tip(t, "topic") != other || tip(t, "main") != mainTip {
		t.Fatal("preview or failed merge changed refs")
	}
}

func TestRefusePendingChangesAndCorruption(t *testing.T) {
	setupTestRepo(t)
	record(t, "base")
	base := tip(t, "main")
	must(t, CreateBranch("topic"))
	must(t, SwitchBranch("topic"))
	write(t, "a", "pending")
	must(t, AddFile([]string{"a"}))
	if SwitchBranch("main") == nil || MergeBranch("main") == nil {
		t.Fatal("staged changes must block checkout and merge")
	}
	must(t, CommitChanges([]string{"topic change"}))
	must(t, SwitchBranch("main"))
	write(t, filepath.Join(objects, tip(t, "topic")), "broken")
	if MergeBranch("topic") == nil || tip(t, "main") != base {
		t.Fatal("merge should refuse corrupt history")
	}
}

func TestRejectInvalidPathsAndRefs(t *testing.T) {
	setupTestRepo(t)
	must(t, os.Mkdir(".git", 0755))
	write(t, ".git/HEAD", "untouched")
	for _, path := range []string{"../outside", ".mygitserver/HEAD", ".git/HEAD"} {
		if AddFile([]string{path}) == nil {
			t.Errorf("accepted path %q", path)
		}
	}
	for _, name := range []string{"../HEAD", "", "../../objects/x", "."} {
		if CreateBranch(name) == nil || SwitchBranch(name) == nil || MergeBranch(name) == nil {
			t.Errorf("accepted branch %q", name)
		}
	}
	if read(t, ".git/HEAD") != "untouched" {
		t.Fatal("metadata file modified")
	}
}

func TestRejectSymlinkedStore(t *testing.T) {
	tempWorkingDir(t)
	must(t, os.Mkdir(".git", 0755))
	if err := os.Symlink(".git", store); err != nil {
		t.Skip("cannot create test symlink:", err)
	}
	if InitializeRepository() == nil || CommitChanges([]string{"unsafe"}) == nil {
		t.Fatal("symlinked store must be rejected")
	}
}
