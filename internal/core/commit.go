package core

import (
	"encoding/json"
	"fmt"
	"path/filepath"
	"slices"
	"strings"
	"time"
)

type commit struct {
	MergeParent string    `json:"merge_parent,omitempty"`
	Parent      string    `json:"parent"`
	Timestamp   time.Time `json:"timestamp"`
	Message     string    `json:"message"`
	Files       tree      `json:"files"`
	Executable  []string  `json:"executable,omitempty"`
	GitRaw      []byte    `json:"git_raw,omitempty"`
}

func readCommit(id string) (commit, error) { return local.readCommit(id) }

func (r repository) readCommit(id string) (commit, error) {
	if id == "" {
		return commit{Files: tree{}}, nil
	}
	data, err := r.readObject(id)
	if err != nil {
		return commit{}, err
	}
	var c commit
	if err := json.Unmarshal(data, &c); err != nil {
		return commit{}, fmt.Errorf("invalid commit %s: %w", id, err)
	}
	if c.Timestamp.IsZero() || c.Message == "" || (c.Parent != "" && !objectID.MatchString(c.Parent)) {
		return commit{}, fmt.Errorf("invalid commit metadata for %s", id)
	}
	if c.MergeParent != "" && (!objectID.MatchString(c.MergeParent) || c.Parent == "" || c.MergeParent == c.Parent) {
		return commit{}, fmt.Errorf("invalid merge parent for %s", id)
	}
	for i, path := range c.Executable {
		if c.Files[path] == "" || (i > 0 && path <= c.Executable[i-1]) {
			return commit{}, fmt.Errorf("invalid executable paths for %s", id)
		}
	}
	return c, c.Files.validate()
}

func currentCommit() (string, string, commit, error) {
	branch, err := currentBranch()
	if err != nil {
		return "", "", commit{}, err
	}
	id, err := branchTip(branch)
	if err != nil {
		return "", "", commit{}, err
	}
	c, err := readCommit(id)
	return branch, id, c, err
}

func CommitChanges(message []string) error {
	msg := strings.TrimSpace(strings.Join(message, " "))
	if msg == "" {
		return fmt.Errorf("commit message is empty")
	}
	branch, parent, head, err := currentCommit()
	if err != nil {
		return err
	}
	if err := local.requireNoMerge(); err != nil {
		return err
	}
	pending, err := readIndex()
	if err != nil {
		return err
	}
	if len(pending) == 0 {
		return fmt.Errorf("nothing staged")
	}
	for name, id := range pending {
		if id == "" {
			if head.Files[name] == "" {
				return fmt.Errorf("unknown deletion %q", name)
			}
			delete(head.Files, name)
			continue
		}
		if _, err := readObject(id); err != nil {
			return err
		}
		head.Files[name] = id
	}
	next := commit{Parent: parent, Timestamp: time.Now().UTC(), Message: msg, Files: head.Files,
		Executable: slices.DeleteFunc(head.Executable, func(name string) bool { return head.Files[name] == "" })}
	if err := next.Files.validate(); err != nil {
		return err
	}
	data, err := json.Marshal(next)
	if err != nil {
		return err
	}
	id, err := writeObject(data)
	if err != nil {
		return err
	}
	if err := replace(filepath.Join(heads, branch), []byte(id)); err != nil {
		return err
	}
	if err := replace(indexPath, []byte("{}")); err != nil {
		return fmt.Errorf("commit %s saved but could not clear index: %w", id, err)
	}
	fmt.Printf("[%s %s] %s\n", branch, id, msg)
	return nil
}

// New GitServer files are non-executable. Preserve imported executable bits
// across content edits. A mode-only change on one side is a separate edit.
func mergeModes(base, ours, theirs commit, files tree) []string {
	var executable []string
	for path := range files {
		_, b := slices.BinarySearch(base.Executable, path)
		_, o := slices.BinarySearch(ours.Executable, path)
		_, t := slices.BinarySearch(theirs.Executable, path)
		if ours.Files[path] == "" || (theirs.Files[path] != "" && o == b) {
			o = t
		}
		if o {
			executable = append(executable, path)
		}
	}
	slices.Sort(executable)
	return executable
}
