package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"strings"
	"testing"
)

// Exercise real CLI processes in two independent repositories. Merge state
// must survive process exits and push must transport both parents.
func TestCLIExchange(t *testing.T) {
	bin := filepath.Join(t.TempDir(), "mygitserver.exe")
	if out, err := exec.Command(filepath.Join(runtime.GOROOT(), "bin", "go"), "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("build: %v: %s", err, out)
	}
	a, b := t.TempDir(), t.TempDir()
	call := func(dir string, wantSuccess bool, args ...string) string {
		t.Helper()
		cmd := exec.Command(bin, args...)
		cmd.Dir = dir
		out, err := cmd.CombinedOutput()
		if (err == nil) != wantSuccess {
			t.Fatalf("%v: %v: %s", args, err, out)
		}
		return string(out)
	}
	save := func(dir, name, data string) {
		t.Helper()
		if err := os.WriteFile(filepath.Join(dir, name), []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
		call(dir, true, "add", name)
		call(dir, true, "commit", "-m", data)
	}
	call(a, true, "init")
	call(b, true, "init")
	if err := os.Mkdir(filepath.Join(a, ".git"), 0755); err != nil {
		t.Fatal(err)
	}
	call(a, false, "-cpuprofile", ".git/profile", "log")
	if _, err := os.Stat(filepath.Join(a, ".git", "profile")); !os.IsNotExist(err) {
		t.Fatal("profile path entered Git metadata")
	}
	save(a, "story", "base")
	call(a, true, "push", b)
	call(b, true, "export", "story")
	call(b, false, "export", "story")
	save(a, "story", "first")
	save(b, "story", "second")
	call(a, false, "push", b)
	if call(b, true, "show", "story") != "second" {
		t.Fatal("remote lost newer changes")
	}
	call(a, false, "pull", b)
	if !strings.Contains(call(a, true, "show", "--conflict", "story"), ">>>>>>> theirs") {
		t.Fatal("missing conflict view")
	}
	call(a, false, "merge", "--continue")
	call(a, true, "merge", "--abort")
	if call(a, true, "show", "story") != "first" {
		t.Fatal("abort did not retain original tip")
	}
	call(a, false, "pull", b)
	call(a, true, "resolve", "--theirs", "story")
	call(a, true, "merge", "--continue")
	call(a, true, "push", b)
	if call(a, true, "show", "story") != "second" || strings.Count(call(b, true, "log"), "commit ") != 4 {
		t.Fatal("merge parents not replicated")
	}
	save(a, "one", "one")
	save(b, "two", "two")
	call(a, true, "pull", b)
	for _, path := range []string{"one", "two"} {
		if call(a, true, "show", path) != path {
			t.Fatal("pull lost file", path)
		}
	}
	call(a, true, "push", b, "archive")
	call(b, true, "checkout", "archive")
	if call(b, true, "show", "one") != "one" {
		t.Fatal("named branch was not published")
	}
}
