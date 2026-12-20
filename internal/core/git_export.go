package core

import (
	"bytes"
	"fmt"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"time"
)

// Synthetic Git identities make repeated exports deterministic. The extra
// timestamp preserves subsecond precision for GitServer's own commit IDs.
func gitCommitBytes(treeID string, parents []string, t time.Time, message string) []byte {
	var b bytes.Buffer
	fmt.Fprintf(&b, "tree %s\n", treeID)
	for _, id := range parents {
		fmt.Fprintf(&b, "parent %s\n", id)
	}
	for _, role := range []string{"author", "committer"} {
		fmt.Fprintf(&b, "%s GitServer <gitserver@localhost> %d +0000\n", role, t.Unix())
	}
	fmt.Fprintf(&b, "gitserver-time %s\n\n%s\n", t.Format(time.RFC3339Nano), message)
	return b.Bytes()
}

type gitWriter struct {
	gitRepo
	blobs, commits map[string]string
}

func (g gitRepo) storeGit(data []byte, args ...string) (string, error) {
	result, err := g.command(data, 128, args...)
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(result))
	if !g.validID(id) {
		return "", fmt.Errorf("unexpected Git object ID")
	}
	return id, nil
}

func (w *gitWriter) storeBlob(id string) (string, error) {
	if blob, ok := w.blobs[id]; ok {
		return blob, nil
	}
	data, err := readObject(id)
	if err != nil {
		return "", err
	}
	blob, err := w.storeGit(data, "hash-object", "-w", "--stdin", "--no-filters")
	if err == nil {
		w.blobs[id] = blob
	}
	return blob, err
}

// Feed each directory to mktree bottom-up, with NUL-delimited paths.
// There is no temporary checkout or Git index.
func (w *gitWriter) storeTree(c commit) (string, error) {
	entries := map[string][]string{".": nil}
	for name, id := range c.Files {
		blob, err := w.storeBlob(id)
		if err != nil {
			return "", err
		}
		mode := "100644"
		if _, ok := slices.BinarySearch(c.Executable, name); ok {
			mode = "100755"
		}
		dir := filepath.Dir(name)
		entries[dir] = append(entries[dir], mode+" blob "+blob+"\t"+filepath.Base(name)+"\x00")
		for p := filepath.Dir(dir); p != "."; p = filepath.Dir(p) {
			if _, ok := entries[p]; ok {
				break
			}
			entries[p] = nil
		}
	}
	var dirs []string
	for dir := range entries {
		if dir != "." {
			dirs = append(dirs, dir)
		}
	}
	// Every non-root parent has a shorter path than its children.
	sort.Slice(dirs, func(i, j int) bool { return len(dirs[i]) > len(dirs[j]) })
	for _, dir := range append(dirs, ".") {
		id, err := w.storeGit([]byte(strings.Join(entries[dir], "")), "mktree", "-z")
		if err != nil {
			return "", err
		}
		if dir == "." {
			return id, nil
		}
		parent := filepath.Dir(dir)
		entries[parent] = append(entries[parent], "040000 tree "+id+"\t"+filepath.Base(dir)+"\x00")
	}
	return "", fmt.Errorf("missing Git root tree")
}

func (w *gitWriter) storeCommit(c commit) (string, error) {
	treeID, err := w.storeTree(c)
	if err != nil {
		return "", err
	}
	var parents []string
	for _, parent := range []string{c.Parent, c.MergeParent} {
		if parent != "" {
			if w.commits[parent] == "" {
				return "", fmt.Errorf("missing parent %s", parent)
			}
			parents = append(parents, w.commits[parent])
		}
	}
	data := c.GitRaw
	if len(data) == 0 {
		data = gitCommitBytes(treeID, parents, c.Timestamp, c.Message)
	} else {
		n, err := parseGitCommit(data)
		if err == nil && len(n.tree) != w.idWidth {
			return "", fmt.Errorf("use the same Git object format as the imported history")
		}
		if err != nil || n.tree != treeID || !slices.Equal(n.parents, parents) || !n.date.Equal(c.Timestamp) || n.message != c.Message {
			return "", fmt.Errorf("imported Git metadata does not match snapshot or parents")
		}
	}
	return w.storeGit(data, "hash-object", "-w", "-t", "commit", "--stdin")
}

// ExportGit publishes one branch only after all reachable snapshots have
// been converted and the existing Git tip has been found in this history.
func ExportGit(path, branch string) error {
	branch, id, err := bridgeTarget(branch)
	if err != nil {
		return err
	}
	if id == "" {
		return fmt.Errorf("no commits to export")
	}
	g, ref, err := openGit(path, branch, true)
	if err != nil {
		return err
	}
	old, err := g.tip(ref, true)
	if err != nil {
		return err
	}
	history, err := local.ancestry(id)
	if err != nil {
		return err
	}
	w := gitWriter{gitRepo: g, blobs: map[string]string{}, commits: map[string]string{}}
	fastForward := old == strings.Repeat("0", g.idWidth)
	slices.Reverse(history.order)
	for _, localID := range history.order {
		native, err := w.storeCommit(history.commits[localID])
		if err != nil {
			return fmt.Errorf("export commit %s: %w", localID, err)
		}
		w.commits[localID] = native
		if native == old {
			fastForward = true
		}
	}
	if !fastForward {
		return fmt.Errorf("Git branch %s has commits missing locally, import it first", branch)
	}
	if _, err := g.command(nil, 128, "update-ref", "--no-deref", ref, w.commits[id], old); err != nil {
		return err
	}
	fmt.Printf("Exported %d commits to Git branch %s at %s\n", len(history.order), branch, w.commits[id])
	return nil
}
