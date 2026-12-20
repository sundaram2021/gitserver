package core

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestRepositoryCheck(t *testing.T) {
	setupTestRepo(t)
	must(t, CheckRepository())
	record(t, "base")
	must(t, CreateBranch("topic"))
	record(t, "main-only")
	must(t, Checkout("topic", true))
	record(t, "topic-only")
	_, _, topic, err := currentCommit()
	must(t, err)
	must(t, Checkout("main", true))
	if Merge("topic", false) == nil {
		t.Fatal("expected conflict")
	}
	must(t, CheckRepository())
	must(t, AbortMerge())
	write(t, "a", "staged")
	must(t, AddFile([]string{"a"}))
	must(t, CheckRepository())
	index, err := readIndex()
	must(t, err)
	for _, id := range []string{topic.Files["a"], index["a"]} {
		path := filepath.Join(objects, id)
		original := read(t, path)
		write(t, path, "corrupt")
		if err := CheckRepository(); err == nil || !strings.Contains(err.Error(), "corrupt object") {
			t.Fatalf("missed corrupt object %q: %v", id, err)
		}
		write(t, path, original)
	}
	must(t, os.Remove(filepath.Join(objects, tip(t, "topic"))))
	if CheckRepository() == nil {
		t.Fatal("missing off-branch commit accepted")
	}
}
