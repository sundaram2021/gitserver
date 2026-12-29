package core

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
)

// A remote is another initialized GitServer directory on a mounted filesystem.
// Validate both the resolved path and the metadata layout before touching it.
func openPeer(path string) (repository, error) {
	root, err := filepath.Abs(path)
	if err != nil {
		return "", err
	}
	root, err = filepath.EvalSymlinks(root)
	if err != nil {
		return "", err
	}
	peer := repository(root)
	if _, err := peer.currentBranch(); err != nil {
		return "", fmt.Errorf("invalid remote: %w", err)
	}
	a, err := os.Stat(store)
	if err != nil {
		return "", err
	}
	b, err := os.Stat(peer.path(store))
	if err != nil {
		return "", err
	}
	if os.SameFile(a, b) {
		return "", fmt.Errorf("remote is the current repository")
	}
	return peer, nil
}

// Only transfer reachable commits and their blobs. Never copy the source
// worktree, config, index or unrelated objects. Verify before moving a ref.
func (g graph) objects() map[string]bool {
	ids := make(map[string]bool)
	for id, c := range g.commits {
		ids[id] = true
		for _, blob := range c.Files {
			ids[blob] = true
		}
	}
	return ids
}

func copyHistory(src, dst repository, g graph) error {
	for id := range g.objects() {
		if _, err := dst.readObject(id); err == nil {
			continue
		} else if !os.IsNotExist(err) {
			return err
		}
		data, err := src.readObject(id)
		if err != nil {
			return err
		}
		if err := replace(dst.path(filepath.Join(objects, id)), encodeObject(data)); err != nil {
			return err
		}
	}
	return nil
}

func Push(path, branch string) error {
	current, id, _, err := currentCommit()
	if err != nil {
		return err
	}
	if id == "" {
		return fmt.Errorf("no commits to push")
	}
	if err := requireCleanIndex(); err != nil {
		return err
	}
	if branch == "" {
		branch = current
	}
	g, err := local.ancestry(id)
	if err != nil {
		return err
	}
	if strings.Contains(path, "://") {
		if err := pushHTTPS(path, branch, id, g); err != nil {
			return err
		}
	} else {
		peer, err := openPeer(path)
		if err != nil {
			return err
		}
		if err := receivePush(local, peer, branch, id, g); err != nil {
			return err
		}
	}
	fmt.Printf("Pushed %s to %s at %s (remote working files unchanged)\n", current, branch, id)
	return nil
}

func receivePush(src, peer repository, branch, id string, g graph) error {
	release, err := peer.lock()
	if err != nil {
		return err
	}
	defer release()
	if err := peer.requireCleanIndex(); err != nil {
		return fmt.Errorf("remote: %w", err)
	}
	old, err := peer.branchTip(branch)
	if err != nil {
		if !os.IsNotExist(err) {
			return err
		}
		active, err := peer.currentBranch()
		if err != nil {
			return err
		}
		if active == branch {
			return fmt.Errorf("remote HEAD points to a missing branch")
		}
	}
	if !g.contains(old) {
		return fmt.Errorf("push rejected: remote %s has commits missing locally, pull first", branch)
	}
	if err := copyHistory(src, peer, g); err != nil {
		return err
	}
	if err := replace(peer.path(filepath.Join(heads, branch)), []byte(id)); err != nil {
		return err
	}
	return nil
}

func Pull(path, branch string) error { return PullInto(path, branch, false) }

func PullInto(path, branch string, worktree bool) error {
	current, err := currentBranch()
	if err != nil {
		return err
	}
	if err := requireCleanIndex(); err != nil {
		return err
	}
	if branch == "" {
		branch = current
	}
	if strings.Contains(path, "://") {
		incoming, err := pullHTTPS(path, branch)
		if err != nil {
			return err
		}
		return integrate(incoming, worktree)
	}
	peer, err := openPeer(path)
	if err != nil {
		return err
	}
	// Capture one published tip. Reachable snapshots are immutable and a
	// read-only peer never needs a write lock for pulling.
	id, err := peer.branchTip(branch)
	if err != nil {
		return err
	}
	g, err := peer.ancestry(id)
	if err != nil {
		return err
	}
	if err := copyHistory(peer, local, g); err != nil {
		return err
	}
	return integrate(id, worktree)
}
