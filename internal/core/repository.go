package core

import (
	"fmt"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"gitserver/internal/utils"
)

const (
	store      = ".mygitserver"
	heads      = store + "/refs/heads"
	objects    = store + "/objects"
	indexPath  = store + "/index.json"
	headPath   = store + "/HEAD"
	headPrefix = "ref: refs/heads/"
)

var (
	branchName = regexp.MustCompile(`^[A-Za-z0-9_][A-Za-z0-9_.-]*$`)
	objectID   = regexp.MustCompile(`^[a-f0-9]{40}$`)
)

func InitializeRepository() error {
	// Never truncate a branch when init runs twice.
	for _, dir := range []string{store, store + "/refs", heads, objects} {
		if err := os.Mkdir(dir, 0755); err != nil {
			return err
		}
	}
	if err := os.WriteFile(heads+"/main", nil, 0644); err != nil {
		return err
	}
	if err := os.WriteFile(indexPath, []byte("{}"), 0644); err != nil {
		return err
	}
	if err := os.WriteFile(headPath, []byte(headPrefix+"main"), 0644); err != nil {
		return err
	}
	fmt.Println("Initialized empty repository in .mygitserver/")
	return nil
}

func readRegular(path string) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() {
		return nil, fmt.Errorf("expected a regular file at %q", path)
	}
	return os.ReadFile(path)
}

// Replace metadata in one rename so an interrupted write cannot truncate a ref.
func replace(path string, data []byte) error {
	f, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return err
	}
	defer os.Remove(f.Name())
	if _, err := f.Write(data); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func currentBranch() (string, error) {
	// Refuse symlinked metadata directories, including links to a real .git.
	for _, dir := range []string{store, store + "/refs", heads, objects} {
		info, err := os.Lstat(dir)
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", fmt.Errorf("expected a directory at %q", dir)
		}
	}
	data, err := readRegular(headPath)
	if err != nil {
		return "", err
	}
	branch, ok := strings.CutPrefix(strings.TrimSpace(string(data)), headPrefix)
	if !ok || !branchName.MatchString(branch) {
		return "", fmt.Errorf("invalid HEAD")
	}
	return branch, nil
}

func branchTip(branch string) (string, error) {
	if !branchName.MatchString(branch) {
		return "", fmt.Errorf("invalid branch name %q", branch)
	}
	data, err := readRegular(filepath.Join(heads, branch))
	if err != nil {
		return "", err
	}
	id := strings.TrimSpace(string(data))
	if id != "" && !objectID.MatchString(id) {
		return "", fmt.Errorf("invalid commit ID on branch %q", branch)
	}
	return id, nil
}

func writeObject(data []byte) (string, error) {
	id := utils.GenerateHash(string(data))
	return id, replace(filepath.Join(objects, id), data)
}

func readObject(id string) ([]byte, error) {
	if !objectID.MatchString(id) {
		return nil, fmt.Errorf("invalid object ID %q", id)
	}
	data, err := readRegular(filepath.Join(objects, id))
	if err != nil {
		return nil, err
	}
	if utils.GenerateHash(string(data)) != id {
		return nil, fmt.Errorf("corrupt object %s", id)
	}
	return data, nil
}
