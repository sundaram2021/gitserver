package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"regexp"

	"gitserver/internal/utils"
)

const worktreeJournal = store + "/WORKTREE.json"

var stageName = regexp.MustCompile(`^worktree-[0-9]+$`)

type change struct {
	Path   string
	Before string
	After  string
}

type transaction struct {
	Stage   string
	Ref     string
	Before  string
	After   string
	Changes []change
}

func planUpdate(stage string, index int, c change) fileUpdate {
	return fileUpdate{name: c.Path, before: c.Before, after: c.After,
		backup:   filepath.Join(stage, fmt.Sprintf("old-%d", index)),
		prepared: filepath.Join(stage, fmt.Sprintf("new-%d", index))}
}

// Prepared files and backups live on the worktree filesystem. The one ref
// rename is the commit point. Record the plan before moving any user file.
func startTransaction(stage, ref, value string, updates []fileUpdate) error {
	old, err := readRegular(ref)
	if err != nil {
		return err
	}
	tx := transaction{Stage: filepath.Base(stage), Ref: ref, Before: string(old), After: value}
	for _, u := range updates {
		tx.Changes = append(tx.Changes, change{u.name, u.before, u.after})
	}
	b, err := json.Marshal(tx)
	if err != nil {
		return err
	}
	return replace(worktreeJournal, b)
}

// RecoverWorktree can itself be interrupted and retried. A matching hash is
// insufficient to remove a new file: the inode must match our staging link.
func RecoverWorktree() error {
	release, err := local.acquire()
	if err != nil {
		return err
	}
	defer release()
	data, err := readRegular(worktreeJournal)
	if os.IsNotExist(err) {
		fmt.Println("No pending worktree update")
		return nil
	}
	if err != nil {
		return err
	}
	var tx transaction
	if err := json.Unmarshal(data, &tx); err != nil {
		return err
	}
	branch := filepath.Base(tx.Ref)
	if !stageName.MatchString(tx.Stage) || (tx.Ref != headPath && (!branchName.MatchString(branch) || tx.Ref != filepath.Join(heads, branch))) || len(tx.Changes) == 0 {
		return fmt.Errorf("invalid worktree journal")
	}
	stage := filepath.Join(store, tx.Stage)
	if info, err := os.Lstat(stage); err != nil || !info.IsDir() {
		return fmt.Errorf("missing or unsafe worktree stage %q", stage)
	}
	current, err := readRegular(tx.Ref)
	if err != nil {
		return err
	}
	switch string(current) {
	case tx.After:
		// All installs completed before publication. Later edits are local.
		fmt.Println("Worktree update already published")
	case tx.Before:
		var undo []fileUpdate
		seen := map[string]bool{}
		for i, c := range tx.Changes {
			if seen[c.Path] || c.Before == c.After || (c.Before != "" && !objectID.MatchString(c.Before)) || (c.After != "" && !objectID.MatchString(c.After)) {
				return fmt.Errorf("invalid worktree change %q", c.Path)
			}
			seen[c.Path] = true
			u := planUpdate(stage, i, c)
			if err := u.inspect(); err != nil {
				return err
			}
			undo = append(undo, u)
		}
		for i := len(undo) - 1; i >= 0; i-- {
			if err := undo[i].rollback(); err != nil {
				return err
			}
		}
		fmt.Println("Rolled back unpublished worktree update")
	default:
		return fmt.Errorf("reference %s changed, inspect %s before recovery", tx.Ref, stage)
	}
	if err := os.Remove(worktreeJournal); err != nil {
		return err
	}
	// Only remove the files belonging to the recorded transaction.
	for i, c := range tx.Changes {
		u := planUpdate(stage, i, c)
		for _, path := range []string{u.prepared, u.backup} {
			if err := os.Remove(path); err != nil && !os.IsNotExist(err) {
				return err
			}
		}
	}
	return os.Remove(stage)
}

func (u *fileUpdate) inspect() error {
	if err := checkParents(u.name, false); err != nil {
		return err
	}
	current, err := os.Lstat(u.name)
	if err != nil && !os.IsNotExist(err) {
		return err
	}
	if u.before != "" {
		backup, err := os.Lstat(u.backup)
		if os.IsNotExist(err) {
			// With no backup, only an unchanged original proves that the
			// update stopped before moving this file.
			data, err := readRegular(u.name)
			if err != nil || utils.GenerateHash(string(data)) != u.before {
				return fmt.Errorf("cannot verify original file %q without its backup", u.name)
			}
			return nil
		}
		if err != nil {
			return err
		}
		if current != nil && os.SameFile(current, backup) {
			return nil // Already restored, possibly edited since.
		}
		data, err := readRegular(u.backup)
		if err != nil || utils.GenerateHash(string(data)) != u.before {
			return fmt.Errorf("missing or changed backup %s", u.backup)
		}
		u.moved = true
	}
	if current != nil {
		prepared, err := os.Lstat(u.prepared)
		if u.after == "" || err != nil || !os.SameFile(current, prepared) {
			return fmt.Errorf("refusing to replace local file %q during recovery", u.name)
		}
		data, err := readRegular(u.name)
		if err != nil || utils.GenerateHash(string(data)) != u.after {
			return fmt.Errorf("local edits to %q, preserve them before recovery", u.name)
		}
		u.installed = true
	}
	return nil
}
