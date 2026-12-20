package core

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

func TestParseGitHeaders(t *testing.T) {
	treeID := strings.Repeat("1", 40)
	parents := []string{strings.Repeat("2", 40), strings.Repeat("3", 40)}
	stamp := time.Unix(1234567890, 987654321).UTC()
	const msg = "message\n\nsecond paragraph"
	data := gitCommitBytes(treeID, parents, stamp, msg)
	n, err := parseGitCommit(data)
	must(t, err)
	if len(n.parents) != 2 || n.tree != treeID || n.message != msg || n.date.Unix() != stamp.Unix() || n.localTime != stamp.Format(time.RFC3339Nano) {
		t.Fatalf("incorrect metadata: %+v", n)
	}
	for _, bad := range [][]byte{
		gitCommitBytes(treeID, append(parents, strings.Repeat("4", 40)), stamp, msg),
		gitCommitBytes(treeID, []string{parents[0], parents[0]}, stamp, msg),
		gitCommitBytes("invalid", parents, stamp, msg),
		gitCommitBytes(treeID, parents, stamp, "\xff"),
		gitCommitBytes(treeID, parents, stamp, "message\x00"),
		bytes.Replace(data, []byte("committer "), []byte("other "), 1),
	} {
		if _, err := parseGitCommit(bad); err == nil {
			t.Errorf("accepted %q", bad)
		}
	}
}

func TestGitExecutableMetadata(t *testing.T) {
	setupTestRepo(t)
	id, err := writeObject([]byte("hello"))
	must(t, err)
	base := commit{Files: tree{"a": id, "b": id}, Executable: []string{"a"}}
	ours := commit{Files: tree{"a": id, "b": id}, Executable: []string{"a", "b"}}
	theirs := commit{Files: tree{"a": id, "b": id}}
	out := mergeModes(base, ours, theirs, ours.Files)
	if len(out) != 1 || out[0] != "b" {
		t.Fatal("mode-only edits were lost")
	}
	if len(mergeModes(base, ours, theirs, tree{})) > 0 {
		t.Fatal("deleted modes retained")
	}
}

func TestGitOutputLimit(t *testing.T) {
	out := boundedOutput{limit: 3}
	_, err := out.Write([]byte("abc"))
	must(t, err)
	if _, err := out.Write([]byte("d")); err == nil || !out.overflow || out.buf.String() != "abc" {
		t.Fatal("output limit failed")
	}
}
