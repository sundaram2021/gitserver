package core

import (
	"os"
	"strings"
	"testing"
)

func TestReplaySeriesAndRecoverPreviousTip(t *testing.T) {
	setupTestRepo(t)
	record(t, "one\ntwo\nthree\n")
	must(t, CreateBranch("topic"))
	record(t, "ONE\ntwo\nthree\n")
	upstream := tip(t, "main")
	must(t, Checkout("topic", true))
	record(t, "one\ntwo\nTHREE\n")
	write(t, "new", "topic")
	must(t, AddFile([]string{"new"}))
	must(t, CommitChanges([]string{"second change"}))
	original := tip(t, "topic")
	must(t, PreviewRebase("main"))
	if tip(t, "topic") != original {
		t.Fatal("preview moved tip")
	}
	write(t, "a", "unsaved")
	if Rebase("main", true) == nil || tip(t, "topic") != original || read(t, "a") != "unsaved" {
		t.Fatal("local edit overwritten")
	}
	write(t, "a", "one\ntwo\nTHREE\n")
	must(t, Rebase("main", true))
	if read(t, "a") != "ONE\ntwo\nTHREE\n" || read(t, "new") != "topic" {
		t.Fatal("merged content lost")
	}
	rebased := tip(t, "topic")
	two, err := readCommit(rebased)
	must(t, err)
	one, err := readCommit(two.Parent)
	must(t, err)
	if one.Parent != upstream || two.Message != "second change" || one.Files["new"] != "" || two.MergeParent != "" || one.MergeParent != "" {
		t.Fatal("wrong replay order or topology")
	}
	backup := "before-rebase-" + original[:12]
	if tip(t, backup) != original || tip(t, "main") != upstream {
		t.Fatal("original branches changed")
	}
	must(t, Rebase("main", true))
	if tip(t, "topic") != rebased {
		t.Fatal("second replay should have been a no-op")
	}
	must(t, Checkout(backup, true))
	if read(t, "a") != "one\ntwo\nTHREE\n" {
		t.Fatal("could not restore pre-rebase snapshot")
	}
}

func TestLateReplayConflictLeavesNoPublishedChanges(t *testing.T) {
	setupTestRepo(t)
	record(t, "base")
	must(t, CreateBranch("feature"))
	record(t, "upstream")
	must(t, Checkout("feature", true))
	write(t, "first", "new")
	must(t, AddFile([]string{"first"}))
	must(t, CommitChanges([]string{"disjoint change"}))
	record(t, "local")
	before := tip(t, "feature")
	if err := Rebase("main", true); err == nil || !strings.Contains(err.Error(), "conflict replaying") {
		t.Fatalf("expected conflict: %v", err)
	}
	refs, err := os.ReadDir(heads)
	must(t, err)
	if len(refs) != 2 || tip(t, "feature") != before || read(t, "a") != "local" || read(t, "first") != "new" {
		t.Fatal("conflict changed state")
	}
	must(t, requireCleanIndex())
}

func TestReplayRejectsPendingAndMergeCommits(t *testing.T) {
	setupTestRepo(t)
	record(t, "base")
	must(t, CreateBranch("topic"))
	must(t, CreateBranch("trunk"))
	record(t, "first")
	must(t, SwitchBranch("topic"))
	write(t, "b", "work")
	must(t, AddFile([]string{"b"}))
	if Rebase("main", false) == nil {
		t.Fatal("pending changes ignored")
	}
	must(t, CommitChanges([]string{"second"}))
	must(t, MergeBranch("main"))
	before := tip(t, "topic")
	must(t, SwitchBranch("trunk"))
	record(t, "trunk")
	must(t, SwitchBranch("topic"))
	if err := Rebase("trunk", false); err == nil || !strings.Contains(err.Error(), "flatten merge") || tip(t, "topic") != before {
		t.Fatal("merge history flattened")
	}
}
