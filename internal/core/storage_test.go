package core

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"gitserver/internal/utils"
)

func TestStorageCompatibilityAndIntegrity(t *testing.T) {
	setupTestRepo(t)
	raw := []byte(compressedHeader + strings.Repeat("event=push\n", 10000))
	id := utils.GenerateHash(string(raw))
	path := filepath.Join(objects, id)
	must(t, os.WriteFile(path, raw, 0600))
	check := func() {
		t.Helper()
		got, err := readObject(id)
		must(t, err)
		if !bytes.Equal(got, raw) {
			t.Fatal("bytes changed")
		}
	}
	check()
	must(t, os.Remove(path))
	written, err := writeObject(raw)
	must(t, err)
	if written != id {
		t.Fatal("object identity changed")
	}
	check()
	packed, err := os.ReadFile(path)
	must(t, err)
	if len(packed) >= len(raw)/5 {
		t.Fatal("compressible file stored raw")
	}
	for _, bad := range [][]byte{packed[:len(packed)-1], append(packed, 1)} {
		must(t, os.WriteFile(path, bad, 0600))
		if _, err := readObject(id); err == nil {
			t.Fatal("corruption missed")
		}
	}
}

func TestOnlyTransferNewObjects(t *testing.T) {
	setupTestRepo(t)
	write(t, "unchanged", strings.Repeat("A", maxRaw+1))
	must(t, AddFile([]string{"unchanged"}))
	record(t, "before")
	base := tip(t, "main")
	record(t, "after")
	head := tip(t, "main")
	g, err := local.ancestry(head)
	must(t, err)
	if _, err := makePack("main", head, g); err == nil {
		t.Fatal("oversized full pack succeeded")
	}
	delta, err := deltaPack("main", head, g, base)
	must(t, err)
	if len(delta.Objects) != 2 {
		t.Fatalf("expected one commit and one file, got %d", len(delta.Objects))
	}
	same, err := deltaPack("main", head, g, head)
	must(t, err)
	if len(same.Objects) != 0 {
		t.Fatal("up-to-date peer got objects")
	}
	if delta.importInto(true) == nil {
		t.Fatal("stale base accepted")
	}
	write(t, heads+"/main", base)
	for id := range delta.Objects {
		must(t, os.Remove(filepath.Join(objects, id)))
	}
	// Staged bytes are not part of the agreed history.
	private, err := writeObject([]byte("pending"))
	must(t, err)
	fake := g.commits[head]
	fake.Files["unrelated"] = private
	raw, err := json.Marshal(fake)
	must(t, err)
	forged := utils.GenerateHash(string(raw))
	delta.Tip = forged
	delta.Objects[forged] = raw
	if delta.importInto(true) == nil || tip(t, "main") != base {
		t.Fatal("accepted unoffered local object")
	}
	delta.Tip = head
	delete(delta.Objects, forged)
	must(t, delta.importInto(true))
	if tip(t, "main") != head {
		t.Fatal("delta not applied")
	}
	must(t, CheckRepository())
}
