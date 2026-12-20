package core

import (
	"fmt"
	"path/filepath"
)

// compare returns commits unique to each branch, newest first.
func compare(current, other string) ([]entry, []entry, error) {
	ours, err := history(current)
	if err != nil {
		return nil, nil, err
	}
	theirs, err := history(other)
	if err != nil {
		return nil, nil, err
	}
	i, j := len(ours), len(theirs)
	for i > 0 && j > 0 && ours[i-1].ID == theirs[j-1].ID {
		i--
		j--
	}
	return ours[:i], theirs[:j], nil
}

func MergeBranch(source string) error {
	current, err := currentBranch()
	if err != nil {
		return err
	}
	if err := requireCleanIndex(); err != nil {
		return err
	}
	ours, incoming, err := compare(current, source)
	if err != nil {
		return err
	}
	if len(incoming) == 0 {
		fmt.Println("Already up to date")
		return nil
	}
	if len(ours) > 0 {
		return fmt.Errorf("cannot fast-forward: %s and %s have diverged", current, source)
	}
	id := incoming[0].ID
	next, err := readCommit(id)
	if err != nil {
		return err
	}
	for _, blob := range next.Files {
		if _, err := readObject(blob); err != nil {
			return err
		}
	}
	if err := replace(filepath.Join(heads, current), []byte(id)); err != nil {
		return err
	}
	fmt.Printf("Fast-forwarded %s to %s (working files unchanged)\n", current, id)
	return nil
}
