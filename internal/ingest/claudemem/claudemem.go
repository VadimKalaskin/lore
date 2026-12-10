// Package claudemem probes for a local claude-mem observation store
// (optional). claude-mem keeps its data behind its own
// worker process and an optional cloud sync; there is no documented local
// file format to read, so this package only reports what it finds and the
// import stays a no-op.
package claudemem

import (
	"os"
	"path/filepath"
	"slices"
	"strings"
)

// Status is the result of Probe.
type Status struct {
	DataDir   string   `json:"data_dir"`
	Exists    bool     `json:"exists"`
	Databases []string `json:"databases"` // *.db / *.sqlite files found
	Supported bool     `json:"supported"`
	Note      string   `json:"note"`
}

// Probe looks for database files in dataDir (default ~/.claude-mem) without
// opening them. settings.json is never read: it may contain API tokens.
func Probe(dataDir string) Status {
	if dataDir == "" {
		if home, err := os.UserHomeDir(); err == nil {
			dataDir = filepath.Join(home, ".claude-mem")
		}
	}
	st := Status{DataDir: dataDir, Databases: []string{}}
	if fi, err := os.Stat(dataDir); err != nil || !fi.IsDir() {
		st.Note = "claude-mem data directory not found; nothing to import"
		return st
	}
	st.Exists = true
	_ = filepath.WalkDir(dataDir, func(p string, d os.DirEntry, err error) error {
		if err != nil {
			return nil
		}
		if d.IsDir() && p != dataDir && strings.Count(strings.TrimPrefix(p, dataDir), string(filepath.Separator)) > 2 {
			return filepath.SkipDir
		}
		ext := strings.ToLower(filepath.Ext(p))
		if !d.IsDir() && slices.Contains([]string{".db", ".sqlite", ".sqlite3"}, ext) {
			st.Databases = append(st.Databases, p)
		}
		return nil
	})
	if len(st.Databases) == 0 {
		st.Note = "no local observation database (claude-mem serves observations through its worker/cloud sync); import is not supported"
	} else {
		st.Note = "a database file exists but its schema is undocumented; import is not supported yet"
	}
	return st
}
