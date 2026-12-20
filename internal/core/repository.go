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

// repository identifies a working directory, never a .git directory.
type repository string

const local repository = "."

func (r repository) path(name string) string { return filepath.Join(string(r), name) }

func (r repository) checkRoot() error {
	root, err := filepath.Abs(string(r))
	if err != nil {
		return err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return err
	}
	for dir := root; dir != filepath.Dir(dir); dir = filepath.Dir(dir) {
		if metadata(filepath.Base(dir)) {
			return fmt.Errorf("cannot operate inside repository metadata")
		}
	}
	return nil
}

func InitializeRepository() error {
	if err := local.checkRoot(); err != nil {
		return err
	}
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
	if err := f.Sync(); err != nil {
		f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	return os.Rename(f.Name(), path)
}

func currentBranch() (string, error) { return local.currentBranch() }

func (r repository) currentBranch() (string, error) {
	if err := r.checkRoot(); err != nil {
		return "", err
	}
	// Refuse symlinked metadata directories, including links to a real .git.
	for _, dir := range []string{store, store + "/refs", heads, objects} {
		info, err := os.Lstat(r.path(dir))
		if err != nil {
			return "", err
		}
		if !info.IsDir() {
			return "", fmt.Errorf("expected a directory at %q", dir)
		}
	}
	data, err := readRegular(r.path(headPath))
	if err != nil {
		return "", err
	}
	branch, ok := strings.CutPrefix(strings.TrimSpace(string(data)), headPrefix)
	if !ok || !branchName.MatchString(branch) {
		return "", fmt.Errorf("invalid HEAD")
	}
	return branch, nil
}

func branchTip(branch string) (string, error) { return local.branchTip(branch) }

func (r repository) branchTip(branch string) (string, error) {
	if !branchName.MatchString(branch) {
		return "", fmt.Errorf("invalid branch name %q", branch)
	}
	data, err := readRegular(r.path(filepath.Join(heads, branch)))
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

func readObject(id string) ([]byte, error) { return local.readObject(id) }

func (r repository) readObject(id string) ([]byte, error) {
	if !objectID.MatchString(id) {
		return nil, fmt.Errorf("invalid object ID %q", id)
	}
	data, err := readRegular(r.path(filepath.Join(objects, id)))
	if err != nil {
		return nil, err
	}
	if utils.GenerateHash(string(data)) != id {
		return nil, fmt.Errorf("corrupt object %s", id)
	}
	return data, nil
}

// LockWrites serializes CLI writers. Never wait for a peer while holding a
// local lock, so simultaneous pushes in opposite directions cannot deadlock.
func LockWrites() (func(), error) { return local.lock() }

func (r repository) lock() (func(), error) {
	release, err := r.acquire()
	if err != nil {
		return nil, err
	}
	if _, err := os.Lstat(r.path(worktreeJournal)); !os.IsNotExist(err) {
		release()
		return nil, fmt.Errorf("pending worktree transaction in %q, run mygitserver recover there first", r)
	}
	return release, nil
}

func (r repository) acquire() (func(), error) {
	if _, err := r.currentBranch(); err != nil {
		return nil, err
	}
	// Also respect an older CLI's exclusive lock file.
	if _, err := os.Lstat(r.path(store + "/write.lock")); !os.IsNotExist(err) {
		return nil, fmt.Errorf("repository lock file present or unreadable")
	}
	return acquireWriter(r.path(store))
}

// CreateProfile keeps optional profiling output out of repository metadata.
// Require a fresh file so a mistaken flag cannot truncate an existing file.
func CreateProfile(path string) (*os.File, error) {
	path = filepath.Clean(path)
	if metadata(filepath.Base(path)) {
		return nil, fmt.Errorf("invalid profile path")
	}
	if err := repository(filepath.Dir(path)).checkRoot(); err != nil {
		return nil, err
	}
	return os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0600)
}
