package export

import (
	"bufio"
	"errors"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Stats counts what Write did.
type Stats struct {
	Written, Unchanged, Deleted int
}

// Write syncs files into dir: changed files are replaced atomically,
// unchanged ones are not touched, and markdown files that carry Marker but
// are no longer part of the export are deleted. Files without the marker are
// never modified; one in the way of an exported path is an error. Hidden
// directories (.git, .obsidian) are skipped.
func Write(dir string, files map[string]string) (Stats, error) {
	var st Stats
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return st, err
	}
	paths := make([]string, 0, len(files))
	for p := range files {
		paths = append(paths, p)
	}
	slices.Sort(paths)

	for _, rel := range paths {
		full := filepath.Join(dir, filepath.FromSlash(rel))
		old, err := os.ReadFile(full)
		switch {
		case err == nil && string(old) == files[rel]:
			st.Unchanged++
			continue
		case err == nil && !hasMarker(old):
			return st, fmt.Errorf("%s exists and was not written by lore export; move it away", full)
		case err != nil && !errors.Is(err, fs.ErrNotExist):
			return st, err
		}
		if err := writeAtomic(full, files[rel]); err != nil {
			return st, err
		}
		st.Written++
	}

	var stale []string
	err := filepath.WalkDir(dir, func(p string, d fs.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.IsDir() {
			if p != dir && strings.HasPrefix(d.Name(), ".") {
				return filepath.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !strings.HasSuffix(d.Name(), ".md") {
			return nil
		}
		rel, err := filepath.Rel(dir, p)
		if err != nil {
			return err
		}
		if _, ok := files[filepath.ToSlash(rel)]; ok {
			return nil
		}
		if ours, err := fileHasMarker(p); err != nil {
			return err
		} else if ours {
			stale = append(stale, p)
		}
		return nil
	})
	if err != nil {
		return st, err
	}
	for _, p := range stale {
		if err := os.Remove(p); err != nil {
			return st, err
		}
		st.Deleted++
		// Drop directories the deletion emptied, up to dir itself.
		for d := filepath.Dir(p); d != filepath.Clean(dir) && strings.HasPrefix(d, filepath.Clean(dir)); d = filepath.Dir(d) {
			if os.Remove(d) != nil {
				break
			}
		}
	}
	return st, nil
}

// hasMarker reports whether content starts with frontmatter containing Marker.
func hasMarker(content []byte) bool {
	sc := bufio.NewScanner(strings.NewReader(string(content)))
	return scanMarker(sc)
}

func fileHasMarker(path string) (bool, error) {
	f, err := os.Open(path)
	if err != nil {
		return false, err
	}
	defer f.Close()
	return scanMarker(bufio.NewScanner(f)), nil
}

func scanMarker(sc *bufio.Scanner) bool {
	sc.Buffer(make([]byte, 0, 64*1024), 1024*1024)
	if !sc.Scan() || sc.Text() != "---" {
		return false
	}
	for sc.Scan() {
		switch sc.Text() {
		case Marker:
			return true
		case "---":
			return false
		}
	}
	return false
}

func writeAtomic(path, content string) error {
	dir := filepath.Dir(path)
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}
	tmp, err := os.CreateTemp(dir, ".lore-export-*")
	if err != nil {
		return err
	}
	defer os.Remove(tmp.Name())
	if _, err := tmp.WriteString(content); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Chmod(0o644); err != nil {
		tmp.Close()
		return err
	}
	if err := tmp.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp.Name(), path); err != nil {
		return fmt.Errorf("write %s: %w", path, err)
	}
	return nil
}
