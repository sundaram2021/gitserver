package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"slices"
)

type replayPlan struct {
	branch, tip, onto string
	from, target      graph
	picks             []entry
}

func planRebase(target string) (replayPlan, error) {
	var p replayPlan
	current, tip, _, err := currentCommit()
	if err != nil {
		return p, err
	}
	if err := requireCleanIndex(); err != nil {
		return p, err
	}
	onto, err := branchTip(target)
	if err != nil {
		return p, err
	}
	p.branch, p.tip, p.onto = current, tip, onto
	p.from, err = local.ancestry(tip)
	if err != nil {
		return p, err
	}
	p.target, err = local.ancestry(onto)
	if err != nil {
		return p, err
	}
	if p.from.contains(onto) || p.target.contains(tip) {
		return p, nil
	}
	if _, err := mergeBase(p.from, p.target); err != nil {
		return p, err
	}
	p.picks = p.from.excluding(p.target)
	slices.Reverse(p.picks)
	for _, pick := range p.picks {
		if p.from.commits[pick.ID].MergeParent != "" {
			return p, fmt.Errorf("replay would flatten merge %.12s, use merge instead", pick.ID)
		}
	}
	return p, nil
}

// PreviewRebase lists commits to replay, oldest first. It never changes refs
// or objects. Only an explicit --apply performs the three-way content checks.
func PreviewRebase(target string) error {
	p, err := planRebase(target)
	if err != nil {
		return err
	}
	fmt.Printf("Dry run: %s onto %s\n", p.branch, target)
	switch {
	case p.from.contains(p.onto):
		fmt.Println("Already up to date")
	case len(p.picks) == 0:
		fmt.Println("Fast-forward possible")
	default:
		for _, e := range p.picks {
			fmt.Printf("pick %s %q\n", e.ID, e.Message)
		}
	}
	return nil
}

// Rebase stages a complete replacement chain before publishing it. Each
// pick is a three-way merge against its original parent. Conflicts leave
// refs, index and working files untouched. There is no partial replay state.
func Rebase(target string, worktree bool) error {
	p, err := planRebase(target)
	if err != nil {
		return err
	}
	if len(p.picks) == 0 {
		return integrate(p.onto, worktree)
	}
	next, onto := p.onto, p.target.commits[p.onto]
	if err := verifySnapshot(onto.Files); err != nil {
		return err
	}
	for _, pick := range p.picks {
		change := p.from.commits[pick.ID]
		base := p.from.commits[change.Parent]
		if err := verifySnapshot(base.Files); err != nil {
			return err
		}
		if err := verifySnapshot(change.Files); err != nil {
			return err
		}
		s := mergeState{Files: tree{}, Conflicts: map[string]bool{}}
		if err := s.combine(base, onto, change); err != nil {
			return err
		}
		if len(s.Conflicts) > 0 {
			return fmt.Errorf("conflict replaying %.12s in %q, no changes published, try merge %s", pick.ID, s.unresolved(), target)
		}
		if err := verifySnapshot(s.Files); err != nil {
			return err
		}
		onto = commit{Parent: next, Files: s.Files, Message: change.Message, Timestamp: change.Timestamp,
			Executable: mergeModes(base, onto, change, s.Files)}
		payload, err := json.Marshal(onto)
		if err != nil {
			return err
		}
		next, err = writeObject(payload)
		if err != nil {
			return err
		}
	}

	backup := "before-rebase-" + p.tip[:12]
	if err := CreateBranch(backup); err != nil {
		return fmt.Errorf("could not create recovery branch %s: %w", backup, err)
	}
	if err := publish(filepath.Join(heads, p.branch), next, onto.Files, worktree); err != nil {
		// The original tip is still current. Only remove our own unused ref.
		if id, e := branchTip(backup); e == nil && id == p.tip {
			os.Remove(filepath.Join(heads, backup))
		}
		return err
	}
	fmt.Printf("Replayed %d commit(s) on %s at %s (%s). Original tip in %s\n", len(p.picks), target, next, worktreeNote(worktree), backup)
	return nil
}
