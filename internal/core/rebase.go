package core

import (
	"fmt"
	"slices"
)

// PreviewRebase lists commits to replay, oldest first. It never changes refs
// or objects. Actual replay requires snapshot diffs and conflict resolution.
func PreviewRebase(target string) error {
	current, err := currentBranch()
	if err != nil {
		return err
	}
	ours, theirs, err := compare(current, target)
	if err != nil {
		return err
	}
	fmt.Printf("Dry run: %s onto %s\n", current, target)
	switch {
	case len(theirs) == 0:
		fmt.Println("Already up to date")
	case len(ours) == 0:
		fmt.Println("Fast-forward possible")
	default:
		slices.Reverse(ours)
		for _, e := range ours {
			fmt.Printf("pick %s %q\n", e.ID, e.Message)
		}
	}
	return nil
}
