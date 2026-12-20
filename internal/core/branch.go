package core

import (
	"fmt"
	"os"
	"path/filepath"
)

func ListBranches() error {
	current, err := currentBranch()
	if err != nil {
		return err
	}
	files, err := os.ReadDir(heads)
	if err != nil {
		return err
	}
	for _, file := range files {
		if !branchName.MatchString(file.Name()) {
			continue
		}
		marker := " "
		if file.Name() == current {
			marker = "*"
		}
		fmt.Println(marker, file.Name())
	}
	return nil
}

func requireCleanIndex() error { return local.requireCleanIndex() }

func (r repository) requireCleanIndex() error {
	if err := r.requireNoMerge(); err != nil {
		return err
	}
	pending, err := r.readIndex()
	if err != nil {
		return err
	}
	if len(pending) > 0 {
		return fmt.Errorf("commit staged changes first")
	}
	return nil
}

func SwitchBranch(name string) error { return Checkout(name, false) }

func Checkout(name string, worktree bool) error {
	if _, err := currentBranch(); err != nil {
		return err
	}
	if err := requireCleanIndex(); err != nil {
		return err
	}
	id, err := branchTip(name)
	if err != nil {
		return err
	}
	next, err := readCommit(id)
	if err != nil {
		return err
	}
	if err := publish(headPath, headPrefix+name, next.Files, worktree); err != nil {
		return err
	}
	fmt.Printf("Switched to %s (%s)\n", name, worktreeNote(worktree))
	return nil
}

func CreateBranch(name string) error {
	if !branchName.MatchString(name) {
		return fmt.Errorf("invalid branch name %q", name)
	}
	_, id, _, err := currentCommit()
	if err != nil {
		return err
	}
	path := filepath.Join(heads, name)
	f, err := os.OpenFile(path, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0644)
	if err != nil {
		return err
	}
	if _, err := f.WriteString(id); err != nil {
		f.Close()
		os.Remove(path)
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	fmt.Printf("Created branch %s\n", name)
	return nil
}
