package core

import (
	"bytes"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
)

// gitRepo always names an explicit local metadata directory. There is no
// repository discovery, checkout, network transfer or revision expression.
type gitRepo struct {
	dir     string
	idWidth int
}

var gitObjectID = regexp.MustCompile(`^(?:[0-9a-f]{40}|[0-9a-f]{64})$`)

func (g gitRepo) validID(id string) bool {
	return len(id) == g.idWidth && gitObjectID.MatchString(id)
}

const (
	gitObjectLimit = 32 << 20
	gitImportLimit = 256 << 20
	gitCommitLimit = 65536
)

type boundedOutput struct {
	buf      bytes.Buffer
	limit    int
	overflow bool
}

func (out *boundedOutput) Write(p []byte) (int, error) {
	if len(p) > out.limit-out.buf.Len() {
		out.overflow = true
		return 0, fmt.Errorf("Git output exceeds %d bytes", out.limit)
	}
	return out.buf.Write(p)
}

// Keep a caller's Git environment (for instance a hook's GIT_DIR or an
// alternate index) from redirecting operations. Only trusted local Git
// repositories should be used, as Git still reads their own configuration.
func (g gitRepo) localCommand(args ...string) *exec.Cmd {
	flags := []string{"--git-dir=" + g.dir, "--no-replace-objects", "--no-pager",
		"-c", "maintenance.auto=false", "-c", "gc.auto=0", "-c", "protocol.allow=never"}
	cmd := exec.Command("git", append(flags, args...)...)
	for _, item := range os.Environ() {
		if !strings.HasPrefix(strings.ToUpper(item), "GIT_") {
			cmd.Env = append(cmd.Env, item)
		}
	}
	cmd.Env = append(cmd.Env, "GIT_NO_LAZY_FETCH=1", "GIT_TERMINAL_PROMPT=0", "GIT_ALLOW_PROTOCOL=")
	return cmd
}

func (g gitRepo) command(input []byte, limit int, args ...string) ([]byte, error) {
	cmd := g.localCommand(args...)
	stdout, stderr := &boundedOutput{limit: limit}, &boundedOutput{limit: 8192}
	cmd.Stdin, cmd.Stdout, cmd.Stderr = bytes.NewReader(input), stdout, stderr
	err := cmd.Run()
	if stdout.overflow {
		return nil, fmt.Errorf("git %s exceeded the remaining %d-byte output limit", args[0], limit)
	}
	if err != nil {
		return nil, fmt.Errorf("git %s: %w (%s)", args[0], err, strings.TrimSpace(stderr.buf.String()))
	}
	return stdout.buf.Bytes(), nil
}

func openGit(path, branch string, export bool) (gitRepo, string, error) {
	if path == "" || strings.Contains(path, "://") || strings.HasPrefix(branch, "-") {
		return gitRepo{}, "", fmt.Errorf("expected a local Git repository and a branch name")
	}
	root, err := filepath.Abs(path)
	if err != nil {
		return gitRepo{}, "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return gitRepo{}, "", err
	}
	if err := repository(root).checkRoot(); err != nil {
		return gitRepo{}, "", err
	}
	dir := filepath.Join(root, ".git")
	if info, err := os.Lstat(dir); os.IsNotExist(err) {
		dir = root
	} else if err != nil || !info.IsDir() {
		return gitRepo{}, "", fmt.Errorf("expected a regular .git directory")
	}
	g := gitRepo{dir: dir}
	info, err := g.command(nil, 128, "rev-parse", "--is-bare-repository", "--is-shallow-repository", "--show-object-format")
	if err != nil {
		return gitRepo{}, "", err
	}
	switch string(info) {
	case "true\nfalse\nsha1\n", "false\nfalse\nsha1\n":
		g.idWidth = 40
	case "true\nfalse\nsha256\n", "false\nfalse\nsha256\n":
		g.idWidth = 64
	default:
		return gitRepo{}, "", fmt.Errorf("expected a complete SHA-1 or SHA-256 Git repository")
	}
	if export {
		if dir != root || !bytes.HasPrefix(info, []byte("true\n")) {
			return gitRepo{}, "", fmt.Errorf("export requires a bare repository, create one with git init --bare")
		}
		if _, err := os.Lstat(filepath.Join(dir, "worktrees")); !os.IsNotExist(err) {
			return gitRepo{}, "", fmt.Errorf("cannot export to a repository with linked worktrees")
		}
	}
	ref := "refs/heads/" + branch
	if _, err := g.command(nil, 128, "check-ref-format", ref); err != nil {
		return gitRepo{}, "", fmt.Errorf("invalid Git branch %q", branch)
	}
	return g, ref, nil
}

// Read one exact ref. An absent destination must still be absent when
// update-ref runs. Never turn a symbolic branch into a direct ref.
func (g gitRepo) tip(ref string, allowMissing bool) (string, error) {
	if _, err := g.command(nil, 4096, "symbolic-ref", "--quiet", "--no-recurse", ref); err == nil {
		return "", fmt.Errorf("refusing symbolic Git branch %q", ref)
	} else {
		var exit *exec.ExitError
		if !errors.As(err, &exit) || exit.ExitCode() != 1 {
			return "", err
		}
	}
	if allowMissing {
		_, err := g.command(nil, 128, "show-ref", "--verify", "--quiet", "--", ref)
		if err != nil {
			var exit *exec.ExitError
			if errors.As(err, &exit) && exit.ExitCode() == 1 {
				return strings.Repeat("0", g.idWidth), nil
			}
			return "", err
		}
	}
	data, err := g.command(nil, 128, "show-ref", "--verify", "--hash", "--", ref)
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(data))
	if !g.validID(id) {
		return "", fmt.Errorf("invalid Git tip for %q", ref)
	}
	return id, nil
}

func bridgeTarget(branch string) (string, string, error) {
	current, id, _, err := currentCommit()
	if err != nil {
		return "", "", err
	}
	if err := requireCleanIndex(); err != nil {
		return "", "", err
	}
	if branch == "" {
		branch = current
	}
	return branch, id, nil
}
