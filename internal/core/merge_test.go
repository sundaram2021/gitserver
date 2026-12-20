package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestLineMerge(t *testing.T) {
	cases := []struct {
		name, base, ours, theirs, want string
		ok                             bool
	}{
		{"different rows", "a\nb\nc", "A\nb\nc", "a\nb\nC", "A\nb\nC", true},
		{"same line", "x\n", "l\n", "r\n", "", false},
		{"same gap", "a\nb\n", "a\nl\nb\n", "a\nr\nb\n", "", false},
		{"ends", "a\r\nb\r\n", "x\r\na\r\nb\r\n", "a\r\nb\r\ny\r\n", "x\r\na\r\nb\r\ny\r\n", true},
		{"delete and insert", "a\nb\nc\n", "b\nc\n", "a\nb\nx\nc\n", "b\nx\nc\n", true},
		{"overlap", "a\nb\nc\n", "a\n", "A\nB\nc\n", "", false},
		{"deduplicate", "a\nb\nc\n", "a\nX\nb\nc\n", "a\nX\nb\nC\n", "a\nX\nb\nC\n", true},
		{"binary", "a\x00", "abc", "abd", "", false},
		{"large", strings.Repeat("row\n", 2000), strings.Repeat("a\n", 2000), "b", "", false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			for _, sides := range [][2]string{{c.ours, c.theirs}, {c.theirs, c.ours}} {
				got, ok := mergeText([]byte(c.base), []byte(sides[0]), []byte(sides[1]))
				if ok != c.ok || string(got) != c.want {
					t.Fatalf("got %q, %v", got, ok)
				}
			}
		})
	}
}

func TestTrueMergeRetainsBothParents(t *testing.T) {
	setupTestRepo(t)
	record(t, "a\nb\nc\n")
	must(t, CreateBranch("topic"))
	must(t, SwitchBranch("topic"))
	record(t, "A\nb\nc\n")
	source := tip(t, "topic")
	must(t, SwitchBranch("main"))
	record(t, "a\nb\nC\n")
	original := tip(t, "main")
	write(t, "a", "uncommitted draft")
	must(t, MergeBranch("topic"))
	_, merged, c, err := currentCommit()
	must(t, err)
	if c.Parent != original || c.MergeParent != source {
		t.Fatalf("incorrect parents %+v", c)
	}
	data, err := Show("", "a")
	must(t, err)
	if string(data) != "A\nb\nC\n" || read(t, "a") != "uncommitted draft" {
		t.Fatal("incorrect merged or working contents")
	}
	must(t, MergeBranch("topic"))
	if tip(t, "main") != merged {
		t.Fatal("remerging a parent must not create a new commit")
	}
	entries, err := history("main")
	must(t, err)
	if len(entries) != 4 {
		t.Fatalf("expected 4 unique commits, got %+v", entries)
	}
	must(t, SwitchBranch("topic"))
	record(t, "A2\nb\nc\n")
	must(t, SwitchBranch("main"))
	must(t, MergeBranch("topic"))
	data, err = Show("", "a")
	must(t, err)
	if string(data) != "A2\nb\nC\n" {
		t.Fatalf("incorrect merge base: %q", data)
	}
}

func TestMergeConflictLifecycle(t *testing.T) {
	setupTestRepo(t)
	record(t, "base")
	must(t, CreateBranch("topic"))
	must(t, SwitchBranch("topic"))
	record(t, "theirs")
	must(t, SwitchBranch("main"))
	record(t, "ours")
	original := tip(t, "main")
	write(t, "a", "local draft")
	if MergeBranch("topic") == nil {
		t.Fatal("expected conflict")
	}
	if ContinueMerge() == nil || SwitchBranch("topic") == nil || MergeBranch("topic") == nil || CommitChanges([]string{"oops"}) == nil {
		t.Fatal("an unresolved merge must guard the active branch")
	}
	for view, want := range map[string]string{"--base": "base", "--ours": "ours", "--theirs": "theirs", "": "ours"} {
		got, err := Show(view, "a")
		must(t, err)
		if string(got) != want {
			t.Fatalf("view %q yielded %q", view, got)
		}
	}
	must(t, Resolve("--theirs", []string{"a"}))
	must(t, AbortMerge())
	if tip(t, "main") != original || read(t, "a") != "local draft" {
		t.Fatal("abort disturbed existing work")
	}
	if MergeBranch("topic") == nil {
		t.Fatal("expected conflict")
	}
	write(t, "a", "manual resolution")
	must(t, AddFile([]string{"a"}))
	write(t, "a", "later draft")
	must(t, ContinueMerge())
	data, err := Show("", "a")
	must(t, err)
	if string(data) != "manual resolution" || read(t, "a") != "later draft" {
		t.Fatal("resolution was not a snapshot")
	}
	if _, err := os.Lstat(mergePath); !os.IsNotExist(err) {
		t.Fatal("unexpected merge state")
	}
}

func TestRemoteGuardsAndCorruptObject(t *testing.T) {
	setupTestRepo(t)
	source, err := os.Getwd()
	must(t, err)
	record(t, "original")
	_, _, c, err := currentCommit()
	must(t, err)
	peer := t.TempDir()
	must(t, os.Chdir(peer))
	must(t, InitializeRepository())
	must(t, os.Chdir(source))
	if Push(source, "") == nil || Push(peer, "../escape") == nil {
		t.Fatal("invalid remote accepted")
	}
	write(t, filepath.Join(peer, store, "write.lock"), "busy")
	if Push(peer, "") == nil {
		t.Fatal("ignored peer lock")
	}
	must(t, os.Remove(filepath.Join(peer, store, "write.lock")))
	write(t, filepath.Join(peer, indexPath), `{"a":"aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"}`)
	if Push(peer, "") == nil {
		t.Fatal("changed staged destination")
	}
	write(t, filepath.Join(peer, indexPath), "{}")
	write(t, filepath.Join(objects, c.Files["a"]), "tampered")
	if Push(peer, "") == nil || read(t, filepath.Join(peer, heads, "main")) != "" {
		t.Fatal("corrupt content published")
	}
	must(t, os.Chdir(peer))
	if Pull(source, "") == nil || read(t, heads+"/main") != "" {
		t.Fatal("corrupt pull advanced branch")
	}
}

func TestRefuseExportThroughSymlink(t *testing.T) {
	setupTestRepo(t)
	must(t, os.Mkdir("nested", 0755))
	write(t, "nested/test", "contents")
	must(t, AddFile([]string{"nested/test"}))
	must(t, CommitChanges([]string{"nested"}))
	must(t, os.Rename("nested", "backup"))
	must(t, os.Mkdir(".git", 0755))
	if err := os.Symlink(".git", "nested"); err != nil {
		t.Skip(err)
	}
	if Export("nested/test") == nil {
		t.Fatal("export followed symlink")
	}
	if _, err := os.Lstat(".git/test"); !os.IsNotExist(err) {
		t.Fatal("export touched Git metadata")
	}
	must(t, os.Remove("nested"))
	must(t, Export("nested/test"))
	if read(t, "nested/test") != "contents" {
		t.Fatal("export contents incorrect")
	}
}
