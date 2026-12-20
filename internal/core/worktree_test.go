package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestWorktreeRestoreAndLocalEdits(t *testing.T) {
	setupTestRepo(t)
	record(t, "base")
	must(t, CreateBranch("topic"))
	must(t, Checkout("topic", true))
	write(t, "a", "modified")
	write(t, "b", "new")
	must(t, AddFile([]string{"a", "b"}))
	must(t, CommitChanges([]string{"topic"}))
	must(t, Checkout("main", true))
	if read(t, "a") != "base" {
		t.Fatal("checkout did not restore tracked content")
	}
	if _, err := os.Stat("b"); !os.IsNotExist(err) {
		t.Fatal("checkout did not remove clean tracked addition")
	}

	write(t, "b", "untracked")
	if Checkout("topic", true) == nil {
		t.Fatal("checkout overwrote untracked file")
	}
	if read(t, "a") != "base" || read(t, "b") != "untracked" || read(t, headPath) != headPrefix+"main" {
		t.Fatal("checkout partially applied")
	}
	must(t, os.Remove("b"))
	write(t, "a", "local draft")
	if Merge("topic", true) == nil || read(t, "a") != "local draft" {
		t.Fatal("merge overwrote local edit")
	}
	must(t, os.Remove("a"))
	if Checkout("topic", true) == nil {
		t.Fatal("checkout replaced an unstaged deletion")
	}
	write(t, "a", "base")
	write(t, "other", "unrelated")
	must(t, Merge("topic", true))
	if read(t, "a") != "modified" || read(t, "b") != "new" || read(t, "other") != "unrelated" {
		t.Fatal("bad fast-forward working files")
	}
}

func TestWorktreeRollback(t *testing.T) {
	setupTestRepo(t)
	record(t, "original")
	old := tip(t, "main")
	newID, err := writeObject([]byte("new"))
	must(t, err)
	// A missing ref directory causes publication to fail after installing files.
	if publish(store+"/nowhere/ref", "unused", tree{"a": newID, "another": newID}, true) == nil {
		t.Fatal("expected failure updating the reference")
	}
	if read(t, "a") != "original" || tip(t, "main") != old {
		t.Fatal("failed to roll back")
	}
	if _, err := os.Stat("another"); !os.IsNotExist(err) {
		t.Fatal("new working file survived rollback")
	}
}

func TestWorktreeRejectsMetadataAndSymlinks(t *testing.T) {
	setupTestRepo(t)
	must(t, os.Mkdir(".git", 0755))
	write(t, ".git/HEAD", "safe")
	id, err := writeObject([]byte("incoming"))
	must(t, err)
	for _, name := range []string{".git/HEAD", "nested/.git/config", "../unsafe", store + "/HEAD"} {
		if publish(headPath, headPrefix+"other", tree{name: id}, true) == nil {
			t.Fatalf("accepted %s", name)
		}
	}
	if err := os.Symlink(".git", "link"); err != nil {
		t.Skip(err)
	}
	if publish(headPath, headPrefix+"other", tree{"link/notes": id}, true) == nil {
		t.Fatal("followed directory link")
	}
	if read(t, ".git/HEAD") != "safe" || read(t, headPath) != headPrefix+"main" {
		t.Fatal("metadata changed")
	}
	if _, err := os.Stat(".git/notes"); !os.IsNotExist(err) {
		t.Fatal("link target changed")
	}
}

func TestStageDeletionAndMergeConflict(t *testing.T) {
	setupTestRepo(t)
	record(t, "base")
	must(t, CreateBranch("other"))
	must(t, SwitchBranch("other"))
	write(t, "a", "pending")
	must(t, AddFile([]string{"a"}))
	if Remove([]string{"a"}) == nil {
		t.Fatal("rm discarded staged bytes")
	}
	write(t, "a", "base")
	must(t, AddFile([]string{"a"}))
	must(t, Remove([]string{"a"}))
	if read(t, "a") != "base" || SwitchBranch("main") == nil {
		t.Fatal("rm touched disk or failed to protect staged change")
	}
	must(t, CommitChanges([]string{"drop"}))
	if _, err := Show("", "a"); err == nil {
		t.Fatal("deleted file still tracked")
	}
	must(t, SwitchBranch("main"))
	record(t, "modify")
	if Merge("other", true) == nil {
		t.Fatal("delete/modify conflict skipped")
	}
	must(t, Resolve("--theirs", []string{"a"}))
	must(t, FinishMerge(true))
	if _, err := os.Stat("a"); !os.IsNotExist(err) {
		t.Fatal("selected deletion was not applied")
	}
}

func TestQuarantineRejectsBadPacks(t *testing.T) {
	setupTestRepo(t)
	record(t, "existing")
	id := tip(t, "main")
	g, err := local.ancestry(id)
	must(t, err)
	p, err := makePack("main", id, g)
	must(t, err)
	// The referenced object exists locally but must also be sent in the pack.
	delete(p.Objects, g.commits[id].Files["a"])
	if p.importInto(true) == nil {
		t.Fatal("incomplete pack allowed to borrow a local object")
	}
	p.Objects["../escape"] = []byte("unwanted")
	if p.importInto(true) == nil {
		t.Fatal("unsafe pack accepted")
	}
	if files, err := filepath.Glob(store + "/incoming-*"); err != nil || len(files) > 0 {
		t.Fatal("quarantine leaked")
	}
	if tip(t, "main") != id {
		t.Fatal("invalid transfer moved reference")
	}
	if _, err := receive(strings.NewReader(`{"branch":"main"}{"branch":"other"}`)); err == nil {
		t.Fatal("trailing payload accepted")
	}
}
