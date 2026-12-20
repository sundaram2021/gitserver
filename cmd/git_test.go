package main

import (
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// Exercise real Git porcelain and GitServer as separate processes. All refs,
// config, identities and objects live in disposable directories.
func TestNativeGitBridge(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		t.Skip("Git CLI unavailable")
	}
	for _, format := range []string{"sha1", "sha256"} {
		t.Run(format, func(t *testing.T) { testNativeGitBridge(t, format) })
	}
}

func testNativeGitBridge(t *testing.T, format string) {
	root := t.TempDir()
	bin := buildCLI(t)
	var env []string
	for _, item := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(item), "GIT_") {
			env = append(env, item)
		}
	}
	env = append(env, "HOME="+root, "GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL="+os.DevNull, "GORACE=atexit_sleep_ms=0")
	call := func(dir string, wantSuccess bool, exe string, args ...string) string {
		t.Helper()
		c := exec.Command(exe, args...)
		c.Dir = dir
		c.Env = env
		out, err := c.CombinedOutput()
		if (err == nil) != wantSuccess || strings.Contains(string(out), "WARNING: DATA RACE") {
			t.Fatalf("%s %q in %s: %v: %s", exe, args, dir, err, out)
		}
		return string(out)
	}
	git := func(dir string, args ...string) string {
		t.Helper()
		opts := []string{"-c", "user.name=Demo", "-c", "user.email=test@example.org", "-c", "commit.gpgSign=false", "-c", "core.autocrlf=false"}
		return strings.TrimSpace(call(dir, true, "git", append(opts, args...)...))
	}
	lab, source, exchange := t.TempDir(), t.TempDir(), t.TempDir()
	run := func(args ...string) string { t.Helper(); return call(lab, true, bin, args...) }
	reject := func(args ...string) string { t.Helper(); return call(lab, false, bin, args...) }
	save := func(dir, name, contents string) {
		t.Helper()
		path := filepath.Join(dir, name)
		if err := os.MkdirAll(filepath.Dir(path), 0755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, []byte(contents), 0644); err != nil {
			t.Fatal(err)
		}
	}
	read := func(dir, name string) string {
		t.Helper()
		b, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			t.Fatal(err)
		}
		return string(b)
	}

	git(source, "init", "-b", "main", "--object-format="+format)
	git(exchange, "init", "--bare", "-b", "main", "--object-format="+format)
	const nested = "x/y/z/hello world"
	const binary = "\x00hello\n\xff\t"
	save(source, nested, binary)
	save(source, "a", "base")
	save(source, "b", "gone")
	git(source, "add", ".")
	git(source, "update-index", "--chmod=+x", nested)
	git(source, "commit", "-m", "base", "-m", "another paragraph")
	git(source, "switch", "-c", "feature/demo")
	save(source, "topic", "topic")
	git(source, "add", "topic")
	git(source, "commit", "-m", "feature")
	feature := git(source, "rev-parse", "HEAD")
	git(source, "switch", "main")
	git(source, "rm", "b")
	git(source, "commit", "-m", "remove")
	git(source, "merge", "--no-ff", "feature/demo", "-m", "join")
	original := git(source, "rev-parse", "HEAD")
	save(source, "a", "uncommitted")
	run("init")
	save(lab, "a", "untracked")
	reject("git-import", "--worktree", source)
	if read(lab, "a") != "untracked" || read(lab, ".mygitserver/refs/heads/main") != "" {
		t.Fatal("unsafe import overwrote local state")
	}
	if err := os.Remove(filepath.Join(lab, "a")); err != nil {
		t.Fatal(err)
	}
	run("git-import", "--worktree", source)
	if read(lab, nested) != binary || read(lab, "a") != "base" || strings.Count(run("log"), "commit ") != 4 {
		t.Fatal("import missed bytes, commits or included an uncommitted edit")
	}
	reject("git-export", source)
	reject("git-export", exchange, "../bad")
	reject("git-import", source, "main~1")
	reject("git-import", source, "missing")
	run("git-export", exchange)
	if git(exchange, "rev-parse", "main") != original || git(exchange, "rev-parse", "main^2") != feature {
		t.Fatal("Git merge or parent IDs changed on round trip")
	}
	git(exchange, "fsck", "--strict")
	if format == "sha256" {
		other := t.TempDir()
		git(other, "init", "--bare", "-b", "main", "--object-format=sha1")
		if !strings.Contains(reject("git-export", other), "same Git object format") {
			t.Error("expected format mismatch to be reported")
		}
		call(other, false, "git", "show-ref", "--verify", "refs/heads/main")
	}
	run("git-export", exchange, "test/review")
	if git(exchange, "rev-parse", "test/review") != original {
		t.Fatal("named branch missing")
	}
	git(exchange, "symbolic-ref", "refs/heads/alias", "refs/heads/main")
	reject("git-export", exchange, "alias")
	if git(exchange, "symbolic-ref", "refs/heads/alias") != "refs/heads/main" {
		t.Fatal("symbolic ref replaced")
	}

	save(lab, "a", "local edit")
	run("add", "a")
	reject("git-export", exchange)
	reject("git-import", source)
	run("commit", "-m", "edit from GitServer")
	localTip := read(lab, ".mygitserver/refs/heads/main")
	run("git-export", exchange)
	run("git-import", exchange)
	if read(lab, ".mygitserver/refs/heads/main") != localTip {
		t.Fatal("local ancestry duplicated")
	}
	clone := filepath.Join(root, "clone")
	git(root, "clone", exchange, clone)
	if read(clone, nested) != binary || read(clone, "a") != "local edit" || git(clone, "rev-parse", "HEAD^") != original || !strings.HasPrefix(git(clone, "ls-tree", "HEAD", nested), "100755") {
		t.Fatal("Git clone lost bytes, parent or executable bit")
	}

	save(clone, "a", "upstream")
	git(clone, "commit", "-am", "change from Git")
	git(clone, "push", "origin", "main")
	upstream := git(exchange, "rev-parse", "main")
	save(lab, "a", "local version")
	run("add", "a")
	run("commit", "-m", "competing edit")
	previous := read(lab, ".mygitserver/refs/heads/main")
	reject("git-export", exchange)
	if git(exchange, "rev-parse", "main") != upstream {
		t.Fatal("non-fast-forward export overwrote Git branch")
	}
	reject("git-import", "--worktree", exchange)
	if read(lab, ".mygitserver/refs/heads/main") != previous || read(lab, "a") != "local version" || run("show", "--theirs", "a") != "upstream" {
		t.Fatal("conflict did not preserve input versions")
	}
	reject("git-export", exchange)
	run("resolve", "--theirs", "a")
	run("merge", "--worktree", "--continue")
	run("git-export", exchange)
	if git(exchange, "rev-parse", "main^2") != upstream || git(exchange, "show", "main:a") != "upstream" {
		t.Fatal("resolved merge did not reach Git")
	}
	git(exchange, "fsck", "--strict")
	previous = read(lab, ".mygitserver/refs/heads/main")
	run("git-import", exchange)
	if read(lab, ".mygitserver/refs/heads/main") != previous {
		t.Fatal("merge changed after round trip")
	}

	// Create a link entry directly in the index, even on a platform without symlinks.
	blob := git(source, "rev-parse", "HEAD:a")
	git(source, "update-index", "--add", "--cacheinfo", "120000,"+blob+",link")
	git(source, "commit", "-m", "unsupported link")
	if !strings.Contains(reject("git-import", source), "unsupported Git mode") || read(lab, ".mygitserver/refs/heads/main") != previous {
		t.Fatal("symlink import changed the local ref")
	}
}

func TestRebaseCLI(t *testing.T) {
	wd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(t.TempDir()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.Chdir(wd); err != nil {
			t.Fatal(err)
		}
	})
	do := func(args ...string) {
		t.Helper()
		if err := run(args); err != nil {
			t.Fatal(err)
		}
	}
	save := func(name, data string) {
		t.Helper()
		if err := os.WriteFile(name, []byte(data), 0644); err != nil {
			t.Fatal(err)
		}
		do("add", name)
		do("commit", "-m", data)
	}
	do("init")
	save("f", "base")
	do("branch", "feature")
	save("upstream", "upstream")
	do("checkout", "--worktree", "feature")
	save("feature", "feature")
	if err := run([]string{"rebase", "main"}); err == nil {
		t.Fatal("missing --apply accepted")
	}
	do("rebase", "--dry-run", "main")
	do("rebase", "--worktree", "--apply", "main")
	if b, err := os.ReadFile("upstream"); err != nil || string(b) != "upstream" {
		t.Fatal("rebase did not apply upstream changes")
	}
}
