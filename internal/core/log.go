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

type graph struct {
	commits map[string]commit
	order   []string // topological order, newest descendants first
}

// Visit both parents, including commits reachable exclusively via a merge.
// Iterative post-order traversal avoids recursion on long histories.
func (r repository) ancestry(tips ...string) (graph, error) {
	return walkCommits(r.readCommit, tips...)
}

func walkCommits(load func(string) (commit, error), tips ...string) (graph, error) {
	g := graph{commits: make(map[string]commit)}
	stack := append([]string(nil), tips...)
	seen := map[string]bool{"": true}
	for len(stack) > 0 {
		id := stack[len(stack)-1]
		if seen[id] {
			stack = stack[:len(stack)-1]
			continue
		}
		c, ok := g.commits[id]
		if !ok {
			var err error
			c, err = load(id)
			if err != nil {
				return graph{}, err
			}
			g.commits[id] = c
		}
		parent := c.MergeParent
		if seen[parent] {
			parent = c.Parent
		}
		if !seen[parent] {
			if _, visiting := g.commits[parent]; visiting {
				return graph{}, fmt.Errorf("cycle in history")
			}
			stack = append(stack, parent)
			continue
		}
		seen[id] = true
		g.order = append(g.order, id)
	}
	for i, j := 0, len(g.order)-1; i < j; i, j = i+1, j-1 {
		g.order[i], g.order[j] = g.order[j], g.order[i]
	}
	return g, nil
}

func (g graph) contains(id string) bool {
	_, seen := g.commits[id]
	return id == "" || seen
}

func (g graph) excluding(other graph) []entry {
	var result []entry
	for _, id := range g.order {
		if !other.contains(id) {
			c := g.commits[id]
			result = append(result, entry{id, c.Message, c.Timestamp})
		}
	}
	return result
}

func localGraph(branch string) (graph, error) {
	id, err := branchTip(branch)
	if err != nil {
		return graph{}, err
	}
	return local.ancestry(id)
}

func history(branch string) ([]entry, error) {
	g, err := localGraph(branch)
	return g.excluding(graph{}), err
}

func compare(current, other string) ([]entry, []entry, error) {
	ours, err := localGraph(current)
	if err != nil {
		return nil, nil, err
	}
	theirs, err := localGraph(other)
	if err != nil {
		return nil, nil, err
	}
	return ours.excluding(theirs), theirs.excluding(ours), nil
}

// Common ancestors are closed under parenthood. Drop all parents of common
// commits to retain only the best merge bases. Criss-cross merges may have
// several, in which case choosing one arbitrarily risks losing an edit.
func mergeBase(ours, theirs graph) (string, error) {
	common := make(map[string]bool)
	for id := range ours.commits {
		if theirs.contains(id) {
			common[id] = true
		}
	}
	for id, c := range ours.commits {
		if theirs.contains(id) {
			delete(common, c.Parent)
			delete(common, c.MergeParent)
		}
	}
	if len(common) > 1 {
		return "", fmt.Errorf("multiple merge bases require manual integration")
	}
	for id := range common {
		return id, nil
	}
	return "", fmt.Errorf("cannot merge unrelated histories")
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
