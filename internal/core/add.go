package core

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"unicode/utf8"
)

// The index contains only pending changes to the current commit's snapshot.
type tree map[string]string

func metadata(name string) bool {
	name = strings.TrimRight(name, " .")
	return strings.EqualFold(name, ".git") || strings.EqualFold(name, store)
}

func validFile(name string) bool {
	if !filepath.IsLocal(name) || filepath.Clean(name) != name || !utf8.ValidString(name) || name == "." {
		return false
	}
	for _, part := range strings.Split(name, string(os.PathSeparator)) {
		if metadata(part) || strings.ContainsAny(part, ":\\\x00") {
			return false
		}
	}
	return true
}

func (files tree) validate() error {
	if files == nil {
		return fmt.Errorf("missing file index")
	}
	for name, id := range files {
		if !validFile(name) || !objectID.MatchString(id) {
			return fmt.Errorf("invalid index entry %q", name)
		}
		for dir := filepath.Dir(name); dir != "."; dir = filepath.Dir(dir) {
			if files[dir] != "" {
				return fmt.Errorf("path is both a file and directory: %q", dir)
			}
		}
	}
	return nil
}

func readIndex() (tree, error) { return local.readIndex() }

func (r repository) readIndex() (tree, error) {
	data, err := readRegular(r.path(indexPath))
	if err != nil {
		return nil, err
	}
	var files tree
	if err := json.Unmarshal(data, &files); err != nil {
		return nil, err
	}
	if files == nil {
		return nil, fmt.Errorf("missing index")
	}
	for name, id := range files {
		if !validFile(name) || (id != "" && !objectID.MatchString(id)) {
			return nil, fmt.Errorf("invalid index entry %q", name)
		}
	}
	return files, nil
}

func readWorkingFile(name string) ([]byte, error) {
	if !validFile(name) {
		return nil, fmt.Errorf("invalid file path %q", name)
	}
	for dir := filepath.Dir(name); dir != "."; dir = filepath.Dir(dir) {
		info, err := os.Lstat(dir)
		if err != nil {
			return nil, err
		}
		if !info.IsDir() {
			return nil, fmt.Errorf("expected a directory at %q", dir)
		}
	}
	return readRegular(name)
}

func AddFile(paths []string) error {
	branch, tip, head, err := currentCommit()
	if err != nil {
		return err
	}
	if state, err := readMerge(); err != nil {
		return err
	} else if state != nil {
		if state.Branch != branch || state.Ours != tip {
			return fmt.Errorf("branch changed during merge")
		}
		return state.resolve("file", paths)
	}
	pending, err := readIndex()
	if err != nil {
		return err
	}
	for _, path := range paths {
		name := filepath.Clean(path)
		data, err := readWorkingFile(name)
		if err != nil {
			return err
		}
		id, err := writeObject(data)
		if err != nil {
			return err
		}
		if head.Files[name] == id {
			delete(pending, name)
		} else {
			pending[name] = id
		}
	}
	return writeIndex(head, pending)
}

// Remove stages a tombstone. It does not remove anything from the worktree.
func Remove(paths []string) error {
	_, _, head, err := currentCommit()
	if err != nil {
		return err
	}
	if err := local.requireNoMerge(); err != nil {
		return err
	}
	pending, err := readIndex()
	if err != nil {
		return err
	}
	for _, name := range paths {
		name = filepath.Clean(name)
		if !validFile(name) || head.Files[name] == "" {
			return fmt.Errorf("%q is not tracked", name)
		}
		if pending[name] != "" {
			return fmt.Errorf("refusing to discard staged changes to %q", name)
		}
		pending[name] = ""
	}
	return writeIndex(head, pending)
}

func writeIndex(head commit, pending tree) error {
	for name, id := range pending {
		if id == "" {
			delete(head.Files, name)
		} else {
			head.Files[name] = id
		}
	}
	if err := head.Files.validate(); err != nil {
		return err
	}
	data, err := json.Marshal(pending)
	if err != nil {
		return err
	}
	if err := replace(indexPath, data); err != nil {
		return err
	}
	fmt.Printf("%d file(s) staged\n", len(pending))
	return nil
}
