package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"time"
)

const mergePath = store + "/MERGE.json"

// Valid file IDs contain only hexadecimal digits. Empty means absent.
const conflictID = "conflict"

// Preserve both original tips and keep the pending snapshot outside the
// regular index. Even a conflicted pull never modifies working files.
type mergeState struct {
	Branch             string
	Base, Ours, Theirs string
	Files              tree
	Conflicts          map[string]bool
}

func (s *mergeState) unresolved() []string {
	var names []string
	for name, pending := range s.Conflicts {
		if pending {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	return names
}

func (r repository) requireNoMerge() error {
	if _, err := os.Lstat(r.path(mergePath)); !os.IsNotExist(err) {
		if err != nil {
			return err
		}
		return fmt.Errorf("merge in progress, use merge --continue or merge --abort")
	}
	return nil
}

func readMerge() (*mergeState, error) {
	data, err := readRegular(mergePath)
	if os.IsNotExist(err) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	var s mergeState
	if err := json.Unmarshal(data, &s); err != nil {
		return nil, err
	}
	if !branchName.MatchString(s.Branch) || !objectID.MatchString(s.Base) || !objectID.MatchString(s.Ours) || !objectID.MatchString(s.Theirs) || s.Ours == s.Theirs || len(s.Conflicts) == 0 {
		return nil, fmt.Errorf("invalid merge state")
	}
	for name := range s.Conflicts {
		if !validFile(name) {
			return nil, fmt.Errorf("invalid conflict path %q", name)
		}
	}
	return &s, s.Files.validate()
}

func activeMerge() (*mergeState, error) {
	branch, tip, _, err := currentCommit()
	if err != nil {
		return nil, err
	}
	s, err := readMerge()
	if err != nil {
		return nil, err
	}
	if s == nil {
		return nil, fmt.Errorf("no merge in progress")
	}
	if branch != s.Branch || tip != s.Ours {
		return nil, fmt.Errorf("branch changed during merge")
	}
	return s, nil
}

func (s *mergeState) save() error {
	if err := s.Files.validate(); err != nil {
		return err
	}
	data, err := json.Marshal(s)
	if err != nil {
		return err
	}
	return replace(mergePath, data)
}

func MergeBranch(source string) error { return Merge(source, false) }

func Merge(source string, worktree bool) error {
	if _, err := currentBranch(); err != nil {
		return err
	}
	incoming, err := branchTip(source)
	if err != nil {
		return err
	}
	return integrate(incoming, worktree)
}

func integrate(incoming string, worktree bool) error {
	current, original, ours, err := currentCommit()
	if err != nil {
		return err
	}
	if err := requireCleanIndex(); err != nil {
		return err
	}
	left, err := local.ancestry(original)
	if err != nil {
		return err
	}
	right, err := local.ancestry(incoming)
	if err != nil {
		return err
	}
	if left.contains(incoming) {
		fmt.Println("Already up to date")
		return nil
	}
	theirs := right.commits[incoming]
	if err := verifySnapshot(ours.Files); err != nil {
		return err
	}
	if err := verifySnapshot(theirs.Files); err != nil {
		return err
	}
	if right.contains(original) {
		if err := publish(filepath.Join(heads, current), incoming, theirs.Files, worktree); err != nil {
			return err
		}
		fmt.Printf("Fast-forwarded %s to %s (%s)\n", current, incoming, worktreeNote(worktree))
		return nil
	}
	base, err := mergeBase(left, right)
	if err != nil {
		return err
	}
	s := mergeState{Branch: current, Base: base, Ours: original, Theirs: incoming, Files: tree{}, Conflicts: make(map[string]bool)}
	if err := s.combine(left.commits[base], ours, theirs); err != nil {
		return err
	}
	if len(s.Conflicts) > 0 {
		if err := s.save(); err != nil {
			return err
		}
		return fmt.Errorf("merge conflicts in %q; inspect with show --conflict, then resolve and run merge --continue", s.unresolved())
	}
	return s.finish(worktree)
}

func (s *mergeState) combine(base, ours, theirs commit) error {
	ancestor := base.Files
	paths := make(map[string]bool)
	for _, files := range []tree{ancestor, ours.Files, theirs.Files} {
		for name := range files {
			paths[name] = true
		}
	}
	for path := range paths {
		b, o, t := ancestor[path], ours.Files[path], theirs.Files[path]
		id, err := mergeFile(b, o, t)
		if err != nil {
			return err
		}
		if id == conflictID {
			s.Conflicts[path] = true
		} else if id != "" {
			s.Files[path] = id
		}
	}
	return nil
}

func verifySnapshot(files tree) error {
	if err := files.validate(); err != nil {
		return err
	}
	for _, id := range files {
		if _, err := readObject(id); err != nil {
			return err
		}
	}
	return nil
}

func mergeFile(base, ours, theirs string) (string, error) {
	switch {
	case ours == theirs || theirs == base:
		return ours, nil
	case ours == base:
		return theirs, nil
	case base == "" || ours == "" || theirs == "":
		return conflictID, nil
	}
	b, err := readObject(base)
	if err != nil {
		return "", err
	}
	o, err := readObject(ours)
	if err != nil {
		return "", err
	}
	t, err := readObject(theirs)
	if err != nil {
		return "", err
	}
	data, ok := mergeText(b, o, t)
	if !ok {
		return conflictID, nil
	}
	return writeObject(data)
}

func (s *mergeState) finish(worktree bool) error {
	if names := s.unresolved(); len(names) > 0 {
		return fmt.Errorf("unresolved paths: %q", names)
	}
	if err := verifySnapshot(s.Files); err != nil {
		return err
	}
	c := commit{Parent: s.Ours, MergeParent: s.Theirs, Files: s.Files, Timestamp: time.Now().UTC(), Message: fmt.Sprintf("Merge %.12s into %s", s.Theirs, s.Branch)}
	base, err := readCommit(s.Base)
	if err != nil {
		return err
	}
	ours, err := readCommit(s.Ours)
	if err != nil {
		return err
	}
	theirs, err := readCommit(s.Theirs)
	if err != nil {
		return err
	}
	c.Executable = mergeModes(base, ours, theirs, c.Files)
	data, err := json.Marshal(c)
	if err != nil {
		return err
	}
	id, err := writeObject(data)
	if err != nil {
		return err
	}
	if err := publish(filepath.Join(heads, s.Branch), id, s.Files, worktree); err != nil {
		return err
	}
	fmt.Printf("Merged into %s at %s (%s)\n", s.Branch, id, worktreeNote(worktree))
	return nil
}

func ContinueMerge() error { return FinishMerge(false) }

func FinishMerge(worktree bool) error {
	s, err := activeMerge()
	if err != nil {
		return err
	}
	index, err := readIndex()
	if err != nil {
		return err
	}
	if len(index) > 0 {
		return fmt.Errorf("unexpected staged changes during merge")
	}
	left, err := local.ancestry(s.Ours)
	if err != nil {
		return err
	}
	right, err := local.ancestry(s.Theirs)
	if err != nil {
		return err
	}
	base, err := mergeBase(left, right)
	if err != nil {
		return err
	}
	if base != s.Base {
		return fmt.Errorf("merge base changed during conflict resolution")
	}
	if err := s.finish(worktree); err != nil {
		return err
	}
	return os.Remove(mergePath)
}

func AbortMerge() error {
	if _, err := currentBranch(); err != nil {
		return err
	}
	if _, err := readRegular(mergePath); err != nil {
		return fmt.Errorf("no readable merge state: %w", err)
	}
	// A merge leaves both the branch and the index alone until --continue.
	return os.Remove(mergePath)
}

func Resolve(side string, paths []string) error {
	s, err := activeMerge()
	if err != nil {
		return err
	}
	return s.resolve(side, paths)
}

func (s *mergeState) resolve(side string, paths []string) error {
	var source commit
	var err error
	switch side {
	case "--ours":
		source, err = readCommit(s.Ours)
	case "--theirs":
		source, err = readCommit(s.Theirs)
	case "file":
	default:
		return fmt.Errorf("expected --ours or --theirs")
	}
	if err != nil {
		return err
	}
	for _, name := range paths {
		name = filepath.Clean(name)
		if _, ok := s.Conflicts[name]; !ok {
			return fmt.Errorf("%q is not a conflict path", name)
		}
		id := source.Files[name]
		if side == "file" {
			data, err := readWorkingFile(name)
			if err != nil {
				return err
			}
			id, err = writeObject(data)
			if err != nil {
				return err
			}
		}
		if id == "" {
			delete(s.Files, name)
		} else {
			s.Files[name] = id
		}
		s.Conflicts[name] = false
	}
	if err := s.save(); err != nil {
		return err
	}
	fmt.Printf("%d unresolved path(s)\n", len(s.unresolved()))
	return nil
}
