package core

import (
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"sort"

	"gitserver/internal/utils"
)

func Status() error {
	return showChanges(true)
}

func showChanges(includeUntracked bool) error {
	branch, _, head, err := currentCommit()
	if err != nil {
		return err
	}
	pending, err := readIndex()
	if err != nil {
		return err
	}
	fmt.Println("On branch", branch)
	var changes []string
	if state, err := readMerge(); err != nil {
		return err
	} else if state != nil {
		fmt.Println("Merge in progress. Resolve conflicts and run merge --continue or merge --abort.")
		for name, open := range state.Conflicts {
			if open {
				changes = append(changes, "conflict  "+name)
			} else {
				changes = append(changes, "resolved  "+name)
			}
		}
	}
	for name, id := range pending {
		if id == "" {
			changes = append(changes, "deleted   "+name)
			delete(head.Files, name)
			continue
		}
		changes = append(changes, "staged    "+name)
		head.Files[name] = id
	}
	for name, id := range head.Files {
		data, err := readWorkingFile(name)
		switch {
		case os.IsNotExist(err):
			changes = append(changes, "missing   "+name)
		case err != nil:
			return err
		case utils.GenerateHash(string(data)) != id:
			changes = append(changes, "modified  "+name)
		}
	}
	if includeUntracked {
		err := filepath.WalkDir(".", func(path string, d fs.DirEntry, err error) error {
			if err != nil {
				return err
			}
			if metadata(d.Name()) && d.IsDir() {
				return fs.SkipDir
			}
			if d.Type().IsRegular() && !metadata(d.Name()) && head.Files[path] == "" {
				changes = append(changes, "untracked "+path)
			}
			return nil
		})
		if err != nil {
			return err
		}
	}
	sort.Strings(changes)
	for _, change := range changes {
		fmt.Println(change)
	}
	if len(changes) == 0 {
		fmt.Println("No changes")
	}
	return nil
}
