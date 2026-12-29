package core

import (
	"bufio"
	"bytes"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

// Preserve imported identities, exact messages, signatures and other headers
// for round trips. The Git tree and parents must be reproduced on export.
type nativeCommit struct {
	tree      string
	parents   []string
	date      time.Time
	message   string
	localTime string
}

func parseGitCommit(data []byte) (nativeCommit, error) {
	var n nativeCommit
	headers, body, found := bytes.Cut(data, []byte("\n\n"))
	if !found || !utf8.Valid(body) || bytes.IndexByte(data, 0) >= 0 {
		return n, fmt.Errorf("invalid Git commit or non-UTF-8 message")
	}
	n.message = strings.TrimSuffix(string(body), "\n")
	if n.message == "" {
		n.message = "(empty Git message)"
	}
	for i, line := range strings.Split(string(headers), "\n") {
		key, value, _ := strings.Cut(line, " ")
		switch key {
		case "tree":
			if i != 0 || !gitObjectID.MatchString(value) {
				return n, fmt.Errorf("invalid Git tree")
			}
			n.tree = value
		case "parent":
			if i != len(n.parents)+1 || len(n.parents) == 2 || len(value) != len(n.tree) || !gitObjectID.MatchString(value) || slices.Contains(n.parents, value) {
				return n, fmt.Errorf("expected at most two distinct Git parents")
			}
			n.parents = append(n.parents, value)
		case "committer":
			fields := strings.Fields(value)
			if len(fields) < 3 || !n.date.IsZero() {
				return n, fmt.Errorf("invalid Git committer")
			}
			stamp, err := strconv.ParseInt(fields[len(fields)-2], 10, 64)
			if err != nil || stamp < 0 || stamp > 253402300799 {
				return n, fmt.Errorf("invalid Git commit date")
			}
			n.date = time.Unix(stamp, 0).UTC()
		case "gitserver-time":
			n.localTime = value
		}
	}
	if n.tree == "" || n.date.IsZero() {
		return n, fmt.Errorf("incomplete Git commit")
	}
	return n, nil
}

type gitReader struct {
	gitRepo
	blobs   map[string]string
	commits map[string]string
	budget  int
	input   io.Writer
	output  *bufio.Reader
}

// One cat-file process for the entire conversion. Require exact object IDs,
// types and byte counts before allocation. Never ask Git to dereference a name.
func (r *gitReader) read(kind, id string) ([]byte, error) {
	if !r.validID(id) {
		return nil, fmt.Errorf("invalid Git ID")
	}
	if _, err := fmt.Fprintln(r.input, id); err != nil {
		return nil, err
	}
	header, err := r.output.ReadSlice('\n')
	if err != nil {
		return nil, err
	}
	parts := strings.Fields(string(header))
	if len(parts) != 3 || parts[0] != id || parts[1] != kind {
		return nil, fmt.Errorf("expected %s %s", kind, id)
	}
	n, err := strconv.Atoi(parts[2])
	if err != nil || n < 0 || n > min(gitObjectLimit, r.budget) {
		return nil, fmt.Errorf("Git %s exceeds import budget", kind)
	}
	r.budget -= n
	data := make([]byte, n+1)
	if _, err := io.ReadFull(r.output, data); err != nil || data[n] != '\n' {
		return nil, fmt.Errorf("truncated Git %s", kind)
	}
	return data[:n], nil
}

func (r *gitReader) snapshot(id string, c *commit) error {
	c.Files = tree{}
	type directory struct{ path, id string }
	stack := []directory{{"", id}}
	width := r.idWidth / 2
	remaining := gitObjectLimit
	for len(stack) > 0 {
		dir := stack[len(stack)-1]
		stack = stack[:len(stack)-1]
		data, err := r.read("tree", dir.id)
		if err != nil {
			return err
		}
		if len(data) == 0 && dir.path != "" {
			return fmt.Errorf("cannot represent empty Git directory %q", dir.path)
		}
		seen := map[string]bool{}
		for len(data) > 0 {
			meta, rest, ok := bytes.Cut(data, []byte{0})
			mode, name, sep := strings.Cut(string(meta), " ")
			if !ok || !sep || len(rest) < width || seen[name] || !validFile(name) || strings.Contains(name, "/") || name == ".." {
				return fmt.Errorf("invalid Git tree entry %q", name)
			}
			seen[name] = true
			path := filepath.Join(dir.path, name)
			remaining -= len(path) + r.idWidth + 10
			if remaining < 0 || len(path) > 4096 {
				return fmt.Errorf("expanded Git tree exceeds import limit")
			}
			oid := hex.EncodeToString(rest[:width])
			data = rest[width:]
			switch mode {
			case "40000":
				stack = append(stack, directory{path, oid})
				continue
			case "100755":
				c.Executable = append(c.Executable, path)
			case "100644":
			default:
				return fmt.Errorf("unsupported Git mode %s for %q (regular files only)", mode, path)
			}
			if r.blobs[oid] == "" {
				blob, err := r.read("blob", oid)
				if err != nil {
					return err
				}
				r.blobs[oid], err = writeObject(blob)
				if err != nil {
					return err
				}
			}
			c.Files[path] = r.blobs[oid]
		}
	}
	slices.Sort(c.Executable)
	return c.Files.validate()
}

func (r *gitReader) importCommit(id string) error {
	data, err := r.read("commit", id)
	if err != nil {
		return err
	}
	n, err := parseGitCommit(data)
	if err != nil {
		return err
	}
	c := commit{Timestamp: n.date, Message: n.message, GitRaw: data}
	for i, parent := range n.parents {
		localID := r.commits[parent]
		if localID == "" {
			return fmt.Errorf("missing Git parent %s", parent)
		}
		if i == 0 {
			c.Parent = localID
		} else {
			c.MergeParent = localID
		}
	}
	if err := r.snapshot(n.tree, &c); err != nil {
		return err
	}
	// A foreign header alone is not an identity claim. Only discard the
	// original bytes when the complete generated commit matches exactly.
	if t, err := time.Parse(time.RFC3339Nano, n.localTime); err == nil && !t.IsZero() && bytes.Equal(data, gitCommitBytes(n.tree, n.parents, t, n.message)) {
		c.GitRaw = nil
		c.Timestamp = t
	}
	payload, err := json.Marshal(c)
	if err != nil {
		return err
	}
	r.commits[id], err = writeObject(payload)
	return err
}

// ImportGit captures one tip and converts its complete ancestry, then uses
// the same worktree checks, merge base and conflict handling as pull.
func ImportGit(path, branch string, worktree bool) error {
	branch, _, err := bridgeTarget(branch)
	if err != nil {
		return err
	}
	g, ref, err := openGit(path, branch, false)
	if err != nil {
		return err
	}
	tip, err := g.tip(ref, false)
	if err != nil {
		return err
	}
	data, err := g.command(nil, (gitCommitLimit+1)*(g.idWidth+1), "rev-list", "--reverse", "--topo-order", "--max-count="+strconv.Itoa(gitCommitLimit+1), tip)
	if err != nil {
		return err
	}
	ids := strings.Fields(string(data))
	if len(ids) == 0 || len(ids) > gitCommitLimit {
		return fmt.Errorf("expected 1–%d Git commits", gitCommitLimit)
	}
	cmd := g.localCommand("cat-file", "--batch")
	in, err := cmd.StdinPipe()
	if err != nil {
		return err
	}
	out, err := cmd.StdoutPipe()
	if err != nil {
		in.Close()
		return err
	}
	if err := cmd.Start(); err != nil {
		return err
	}
	defer func() {
		if cmd.ProcessState == nil {
			in.Close()
			cmd.Process.Kill()
			cmd.Wait()
		}
	}()
	r := gitReader{gitRepo: g, input: in, output: bufio.NewReader(out), blobs: map[string]string{}, commits: map[string]string{}, budget: gitImportLimit}
	for _, id := range ids {
		if !g.validID(id) {
			return fmt.Errorf("invalid Git commit ID")
		}
		if err := r.importCommit(id); err != nil {
			return fmt.Errorf("import Git commit %s: %w", id, err)
		}
	}
	in.Close()
	if err := cmd.Wait(); err != nil {
		return fmt.Errorf("git cat-file: %w", err)
	}
	if r.commits[tip] == "" {
		return fmt.Errorf("missing Git tip")
	}
	fmt.Printf("Imported %d commits from %s at %s\n", len(ids), branch, tip)
	return integrate(r.commits[tip], worktree)
}
