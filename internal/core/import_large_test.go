package core

import (
	"bytes"
	"fmt"
	"os/exec"
	"strings"
	"testing"
)

func TestBatchImportLongHistory(t *testing.T) {
	if testing.Short() {
		t.Skip("long history")
	}
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("requires Git")
	}
	setupTestRepo(t)
	if b, err := exec.Command("git", "init", "-q", "--bare", "-b", "main", "source.git").CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	const count = 5000
	var data bytes.Buffer
	for i := 1; i <= count; i++ {
		fmt.Fprintf(&data, "commit refs/heads/main\ncommitter Test <test@example.org> %d +0000\ndata 1\nx\nM 100644 inline a\ndata %d\n%d\n\n", 1000000000+i, len(fmt.Sprint(i)), i)
	}
	c := exec.Command("git", "-C", "source.git", "fast-import", "--quiet")
	c.Stdin = &data
	if b, err := c.CombinedOutput(); err != nil {
		t.Fatalf("%s: %v", b, err)
	}
	must(t, ImportGit("source.git", "main", true))
	g, err := localGraph("main")
	must(t, err)
	if len(g.order) != count || strings.TrimSpace(read(t, "a")) != fmt.Sprint(count) {
		t.Fatal("history truncated")
	}
	must(t, CheckRepository())
}
