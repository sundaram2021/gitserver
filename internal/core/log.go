package core

import (
	"fmt"
	"time"
)

type entry struct {
	ID      string
	Message string
	Date    time.Time
}

// history follows the single parent chain from the tip to its root.
func history(branch string) ([]entry, error) {
	id, err := branchTip(branch)
	if err != nil {
		return nil, err
	}
	var result []entry
	seen := make(map[string]bool)
	for id != "" {
		if seen[id] {
			return nil, fmt.Errorf("cycle in history at %s", id)
		}
		seen[id] = true
		c, err := readCommit(id)
		if err != nil {
			return nil, err
		}
		result = append(result, entry{id, c.Message, c.Timestamp})
		id = c.Parent
	}
	return result, nil
}

func Log() error {
	branch, err := currentBranch()
	if err != nil {
		return err
	}
	entries, err := history(branch)
	if err != nil {
		return err
	}
	fmt.Println("Commit history for", branch)
	for _, e := range entries {
		fmt.Printf("commit %s\nDate: %s\n    %s\n\n", e.ID, e.Date.Format(time.RFC3339), e.Message)
	}
	return nil
}
