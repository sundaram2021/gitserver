package core

// Diff summarizes tracked files that differ from HEAD or the index.
func Diff() error {
	return showChanges(false)
}
