package core

import (
	"bytes"
	"encoding/json"
	"fmt"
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
}

func (r *gitReader) read(args ...string) ([]byte, error) {
	data, err := r.command(nil, min(gitObjectLimit, r.budget), args...)
	r.budget -= len(data)
	return data, err
}

func (r *gitReader) snapshot(id string, c *commit) error {
	listing, err := r.read("ls-tree", "-r", "-t", "-z", "--full-tree", id)
	if err != nil {
		return err
	}
	c.Files = tree{}
	// Git can encode an explicit empty subtree. A flat file snapshot
	// cannot represent it, so fail here instead of losing it on export.
	emptyDirs := map[string]bool{}
	for len(listing) > 0 {
		var item []byte
		var ok bool
		item, listing, ok = bytes.Cut(listing, []byte{0})
		meta, raw, sep := bytes.Cut(item, []byte{'\t'})
		parts := strings.Fields(string(meta))
		path := filepath.FromSlash(string(raw))
		if !ok || !sep || !validFile(path) || c.Files[path] != "" || len(parts) != 3 || !r.validID(parts[2]) {
			return fmt.Errorf("invalid Git tree entry %q", path)
		}
		delete(emptyDirs, filepath.Dir(path))
		if parts[0] == "040000" && parts[1] == "tree" {
			emptyDirs[path] = true
			continue
		}
		if parts[1] != "blob" || (parts[0] != "100644" && parts[0] != "100755") {
			return fmt.Errorf("unsupported Git mode %s for %q (regular files only)", parts[0], path)
		}
		if parts[0] == "100755" {
			c.Executable = append(c.Executable, path)
		}
		blob := parts[2]
		if r.blobs[blob] == "" {
			data, err := r.read("cat-file", "blob", blob)
			if err != nil {
				return err
			}
			r.blobs[blob], err = writeObject(data)
			if err != nil {
				return err
			}
		}
		c.Files[path] = r.blobs[blob]
	}
	for dir := range emptyDirs {
		return fmt.Errorf("cannot represent empty Git directory %q", dir)
	}
	slices.Sort(c.Executable)
	return c.Files.validate()
}

func (r *gitReader) importCommit(id string) error {
	data, err := r.read("cat-file", "commit", id)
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
	r := gitReader{gitRepo: g, blobs: map[string]string{}, commits: map[string]string{}, budget: gitImportLimit}
	for _, id := range ids {
		if !g.validID(id) {
			return fmt.Errorf("invalid Git commit ID")
		}
		if err := r.importCommit(id); err != nil {
			return fmt.Errorf("import Git commit %s: %w", id, err)
		}
	}
	if r.commits[tip] == "" {
		return fmt.Errorf("missing Git tip")
	}
	fmt.Printf("Imported %d commits from %s at %s\n", len(ids), branch, tip)
	return integrate(r.commits[tip], worktree)
}
