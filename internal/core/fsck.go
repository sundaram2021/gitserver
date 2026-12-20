package core

import (
	"fmt"
	"os"
)

// CheckRepository checks every branch (including rebase backups), pending
// merge inputs and staged data under a single lock. Shared histories and
// blobs are traversed once. Unreachable objects are never pruned.
func CheckRepository() error {
	release, err := LockWrites()
	if err != nil {
		return err
	}
	defer release()
	branch, tip, head, err := currentCommit()
	if err != nil {
		return err
	}
	entries, err := os.ReadDir(heads)
	if err != nil {
		return err
	}
	var tips []string
	for _, entry := range entries {
		id, err := branchTip(entry.Name())
		if err != nil {
			return fmt.Errorf("branch %q: %w", entry.Name(), err)
		}
		tips = append(tips, id)
	}
	index, err := readIndex()
	if err != nil {
		return err
	}
	for path, id := range index {
		if id == "" && head.Files[path] == "" {
			return fmt.Errorf("staged deletion of unknown file %q", path)
		}
	}
	merge, err := readMerge()
	if err != nil {
		return err
	}
	if merge != nil {
		if merge.Branch != branch || merge.Ours != tip || len(index) > 0 {
			return fmt.Errorf("inconsistent merge state")
		}
		ours, err := local.ancestry(tip)
		if err != nil {
			return err
		}
		theirs, err := local.ancestry(merge.Theirs)
		if err != nil {
			return err
		}
		base, err := mergeBase(ours, theirs)
		if err != nil || base != merge.Base {
			return fmt.Errorf("invalid merge base")
		}
		tips = append(tips, merge.Theirs)
	}
	history, err := local.ancestry(tips...)
	if err != nil {
		return err
	}
	seen := map[string]bool{}
	check := func(files tree) error {
		for name, id := range files {
			if id != "" && !seen[id] {
				if _, err := readObject(id); err != nil {
					return fmt.Errorf("file %q: %w", name, err)
				}
				seen[id] = true
			}
		}
		return nil
	}
	for _, id := range history.order {
		if err := check(history.commits[id].Files); err != nil {
			return fmt.Errorf("commit %s: %w", id, err)
		}
	}
	if err := check(index); err != nil {
		return fmt.Errorf("index: %w", err)
	}
	if merge != nil {
		if err := check(merge.Files); err != nil {
			return fmt.Errorf("merge: %w", err)
		}
	}
	fmt.Printf("OK: %d branches, %d commits, %d unique file objects\n", len(entries), len(history.order), len(seen))
	return nil
}
