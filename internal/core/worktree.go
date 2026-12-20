package core

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"

	"gitserver/internal/utils"
)

func worktreeNote(update bool) string {
	if update {
		return "working files updated"
	}
	return "working files unchanged"
}

type fileUpdate struct {
	name, before, after string
	backup, prepared    string
	moved, installed    bool
}

// Check path components from the top down. Only create directories during
// installation, after the complete set of changes has passed preflight.
func checkParents(name string, create bool) error {
	if !validFile(name) {
		return fmt.Errorf("invalid path %q", name)
	}
	dir := "."
	parts := strings.Split(name, string(os.PathSeparator))
	for _, part := range parts[:len(parts)-1] {
		dir = filepath.Join(dir, part)
		info, err := os.Lstat(dir)
		if os.IsNotExist(err) {
			if !create {
				return nil
			}
			if err := os.Mkdir(dir, 0755); err != nil {
				return err
			}
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("unsafe directory %q", dir)
		}
		for _, meta := range []string{".git", store} {
			if _, err := os.Lstat(filepath.Join(dir, meta)); !os.IsNotExist(err) {
				return fmt.Errorf("refusing to change nested repository %q", dir)
			}
		}
	}
	return nil
}

func worktreePlan(old, next tree, stage string) ([]fileUpdate, error) {
	paths := map[string]bool{}
	for name := range old {
		paths[name] = true
	}
	for name := range next {
		paths[name] = true
	}
	var names []string
	for name := range paths {
		if old[name] != next[name] {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	var updates []fileUpdate
	for _, name := range names {
		if err := checkParents(name, false); err != nil {
			return nil, err
		}
		data, err := readRegular(name)
		have := ""
		if err == nil {
			have = utils.GenerateHash(string(data))
		} else if !os.IsNotExist(err) {
			return nil, err
		}
		if have == next[name] {
			continue
		}
		if have != old[name] {
			return nil, fmt.Errorf("refusing to overwrite local changes or untracked file %q", name)
		}
		u := planUpdate(stage, len(updates), change{name, old[name], next[name]})
		if u.after != "" {
			data, err := readObject(u.after)
			if err != nil {
				return nil, err
			}
			mode := os.FileMode(0644)
			if have != "" {
				info, err := os.Lstat(name)
				if err != nil {
					return nil, err
				}
				mode = info.Mode().Perm()
			}
			if err := os.WriteFile(u.prepared, data, mode); err != nil {
				return nil, err
			}
		}
		updates = append(updates, u)
	}
	return updates, nil
}

func (u *fileUpdate) install() error {
	if err := checkParents(u.name, true); err != nil {
		return err
	}
	if u.before != "" {
		if err := os.Rename(u.name, u.backup); err != nil {
			return err
		}
		u.moved = true
		data, err := readRegular(u.backup)
		if err != nil || utils.GenerateHash(string(data)) != u.before {
			return fmt.Errorf("working file %q changed during update", u.name)
		}
	}
	if u.after != "" {
		// A hard link fails atomically if someone created a file after preflight.
		if err := os.Link(u.prepared, u.name); err != nil {
			return err
		}
		u.installed = true
	}
	return nil
}

func (u *fileUpdate) rollback() error {
	if !u.installed && !u.moved {
		return nil
	}
	if err := checkParents(u.name, false); err != nil {
		return err
	}
	if u.installed {
		installed, err := os.Lstat(u.name)
		if err != nil {
			return err
		}
		prepared, err := os.Lstat(u.prepared)
		if err != nil || !os.SameFile(prepared, installed) {
			return fmt.Errorf("local replacement while rolling back %q", u.name)
		}
		data, err := readRegular(u.name)
		if err != nil || utils.GenerateHash(string(data)) != u.after {
			return fmt.Errorf("local change while rolling back %q", u.name)
		}
		if err := os.Remove(u.name); err != nil {
			return err
		}
	}
	if u.moved {
		return os.Link(u.backup, u.name)
	}
	return nil
}

// Publish a ref only after all requested file updates succeeded. Roll back
// ordinary errors, retaining backups if a concurrent edit prevents rollback.
func publish(ref, value string, next tree, worktree bool) (err error) {
	if !worktree {
		return replace(ref, []byte(value))
	}
	_, _, current, err := currentCommit()
	if err != nil {
		return err
	}
	if err := verifySnapshot(next); err != nil {
		return err
	}
	stage, err := os.MkdirTemp(store, "worktree-")
	if err != nil {
		return err
	}
	var updates []fileUpdate
	journaled := false
	defer func() {
		if err != nil {
			var undo error
			for i := len(updates) - 1; i >= 0; i-- {
				undo = errors.Join(undo, updates[i].rollback())
			}
			if undo != nil {
				err = fmt.Errorf("%w; rollback failed, recovery files in %s: %v", err, stage, undo)
				return
			}
		}
		if journaled {
			if cleanupErr := os.Remove(worktreeJournal); cleanupErr != nil {
				fmt.Fprintln(os.Stderr, "Worktree cleanup pending, run mygitserver recover:", cleanupErr)
				return
			}
		}
		os.RemoveAll(stage)
	}()
	updates, err = worktreePlan(current.Files, next, stage)
	if err != nil {
		return err
	}
	if len(updates) > 0 {
		if err := startTransaction(stage, ref, value, updates); err != nil {
			return err
		}
		journaled = true
	}
	for i := range updates {
		if err := updates[i].install(); err != nil {
			return err
		}
	}
	return replace(ref, []byte(value))
}
