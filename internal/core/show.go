package core

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
)

// Show returns stored bytes. Conflict views are generated on demand so
// existing local edits are never replaced by conflict markers.
func Show(view, name string) ([]byte, error) {
	name = filepath.Clean(name)
	if !validFile(name) {
		return nil, fmt.Errorf("invalid file path %q", name)
	}
	_, _, head, err := currentCommit()
	if err != nil {
		return nil, err
	}
	if view == "" {
		id := head.Files[name]
		if id == "" {
			return nil, fmt.Errorf("no file %q in the current snapshot", name)
		}
		return readObject(id)
	}
	s, err := activeMerge()
	if err != nil {
		return nil, err
	}
	if view == "--merged" {
		if s.Conflicts[name] {
			return nil, fmt.Errorf("unresolved path %q", name)
		}
		return readObject(s.Files[name])
	}
	if _, ok := s.Conflicts[name]; !ok {
		return nil, fmt.Errorf("no conflict at %q", name)
	}
	read := func(tip string) ([]byte, error) {
		c, err := readCommit(tip)
		if err != nil {
			return nil, err
		}
		id := c.Files[name]
		if id == "" && view == "--conflict" {
			return nil, nil
		}
		if id == "" {
			return nil, fmt.Errorf("path %q absent in %s", name, view)
		}
		return readObject(id)
	}
	switch view {
	case "--ours":
		return read(s.Ours)
	case "--theirs":
		return read(s.Theirs)
	case "--base":
		return read(s.Base)
	case "--conflict":
		var buf bytes.Buffer
		for _, section := range []struct{ label, id string }{{"<<<<<<< ours", s.Ours}, {"||||||| base", s.Base}, {"=======", s.Theirs}} {
			data, err := read(section.id)
			if err != nil {
				return nil, err
			}
			if _, ok := textLines(data); !ok {
				return nil, fmt.Errorf("use --ours or --theirs for binary or large files")
			}
			fmt.Fprintln(&buf, section.label)
			buf.Write(data)
			if len(data) > 0 && data[len(data)-1] != '\n' {
				buf.WriteByte('\n')
			}
		}
		fmt.Fprintln(&buf, ">>>>>>> theirs")
		return buf.Bytes(), nil
	default:
		return nil, fmt.Errorf("unknown snapshot view %q", view)
	}
}

// Export only creates a new working file. It never opens an existing file,
// follows a symlink or writes within repository metadata.
func Export(name string) error {
	name = filepath.Clean(name)
	data, err := Show("", name)
	if err != nil {
		return err
	}
	var missing []string
	for d := filepath.Dir(name); d != "."; d = filepath.Dir(d) {
		info, err := os.Lstat(d)
		if os.IsNotExist(err) {
			missing = append(missing, d)
			continue
		}
		if err != nil {
			return err
		}
		if !info.IsDir() {
			return fmt.Errorf("unsafe directory %q", d)
		}
	}
	for i := len(missing) - 1; i >= 0; i-- {
		if err := os.Mkdir(missing[i], 0755); err != nil {
			return err
		}
	}
	f, err := os.OpenFile(name, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0644)
	if err != nil {
		return err
	}
	if _, err := f.Write(data); err != nil {
		f.Close()
		os.Remove(name)
		return err
	}
	return f.Close()
}
