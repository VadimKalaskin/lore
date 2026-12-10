package docs

import (
	"path/filepath"
	"slices"
	"strings"

	"github.com/VadimKalaskin/lore/internal/redact"
)

// MemoryFile is one Claude Code auto-memory file
// (~/.claude/projects/<encoded cwd>/memory/*.md).
type MemoryFile struct {
	Path string
	// Dir is the encoded project directory name, e.g. -Users-alice-code-be.
	Dir string
}

// FindClaudeMemory lists memory files under claudeDir (~/.claude), sorted.
// The MEMORY.md index is skipped: it only points at the other files. The
// directory is only read.
func FindClaudeMemory(claudeDir string, denylist []string) ([]MemoryFile, error) {
	matches, err := filepath.Glob(filepath.Join(claudeDir, "projects", "*", "memory", "*.md"))
	if err != nil {
		return nil, err
	}
	slices.Sort(matches)
	var out []MemoryFile
	for _, m := range matches {
		if filepath.Base(m) == "MEMORY.md" || redact.Denied(m, denylist) {
			continue
		}
		out = append(out, MemoryFile{Path: m, Dir: filepath.Base(filepath.Dir(filepath.Dir(m)))})
	}
	return out, nil
}

// EncodeProjectDir mirrors how Claude Code names per-project directories:
// every character other than ASCII letters and digits becomes '-'.
func EncodeProjectDir(path string) string {
	return strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' {
			return r
		}
		return '-'
	}, filepath.Clean(path))
}

// MatchProject maps an encoded directory name to the project whose path
// encodes to it, or to a prefix of it followed by '-' (subdirectories and
// worktrees inside the repository). The longest match wins; "" = none.
func MatchProject(dir string, projectPaths map[string][]string) string {
	best, bestLen := "", 0
	for slug, paths := range projectPaths {
		for _, p := range paths {
			enc := EncodeProjectDir(p)
			if (dir == enc || strings.HasPrefix(dir, enc+"-")) && len(enc) > bestLen {
				best, bestLen = slug, len(enc)
			}
		}
	}
	return best
}
