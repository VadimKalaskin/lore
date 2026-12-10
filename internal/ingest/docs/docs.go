// Package docs finds documents to import in repositories: agent
// instructions (CLAUDE.md, AGENTS.md) and, with Options.DocsDirs, markdown
// under any docs/ directory (including ADRs in docs/adr). It never returns
// denylisted or git-ignored files.
package docs

import (
	"bytes"
	"context"
	"io/fs"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/VadimKalaskin/lore/internal/redact"
)

// DefaultNames are agent-instruction files imported at any depth.
var DefaultNames = []string{"CLAUDE.md", "AGENTS.md"}

// skipDirs are never descended into: dependency caches and build output.
var skipDirs = []string{
	".git", "node_modules", "vendor", ".dart_tool", "Pods", "build", "dist", ".venv", "venv",
	"__pycache__", "target", ".idea", ".gradle", ".next", "storage", "bootstrap", ".claude",
}

// Options configure Find.
type Options struct {
	Names    []string
	Exclude  []string // config `exclude` globs (absolute paths)
	Denylist []string // config `secrets_denylist` (base-name globs)
	MaxDepth int
	// DocsDirs also returns *.md files that have a `docs` directory in their
	// path relative to root (docs/**/*.md, src/svc/docs/adr/0001.md, …).
	DocsDirs bool
}

// Find returns absolute paths of matching files under root, sorted.
func Find(ctx context.Context, root string, opts Options) ([]string, error) {
	if len(opts.Names) == 0 {
		opts.Names = DefaultNames
	}
	if opts.MaxDepth <= 0 {
		opts.MaxDepth = 6
	}
	var found []string
	err := filepath.WalkDir(root, func(path string, d fs.DirEntry, err error) error {
		if err != nil {
			// Unreadable directories are skipped, not fatal.
			if d != nil && d.IsDir() && path != root {
				return fs.SkipDir
			}
			return nil
		}
		if ctx.Err() != nil {
			return ctx.Err()
		}
		rel, _ := filepath.Rel(root, path)
		if d.IsDir() {
			if path == root {
				return nil
			}
			if slices.Contains(skipDirs, d.Name()) || strings.Count(rel, string(filepath.Separator)) >= opts.MaxDepth ||
				matchAny(opts.Exclude, path+"/") {
				return fs.SkipDir
			}
			return nil
		}
		if !d.Type().IsRegular() || !(slices.Contains(opts.Names, d.Name()) || opts.DocsDirs && inDocsDir(rel)) {
			return nil
		}
		if redact.Denied(path, opts.Denylist) || matchAny(opts.Exclude, path) {
			return nil
		}
		found = append(found, path)
		return nil
	})
	if err != nil {
		return nil, err
	}
	ignored := gitIgnored(ctx, root, found)
	found = slices.DeleteFunc(found, func(p string) bool { return ignored[p] })
	slices.Sort(found)
	return found, nil
}

// inDocsDir reports a markdown file below a directory named docs.
func inDocsDir(rel string) bool {
	if !strings.EqualFold(filepath.Ext(rel), ".md") {
		return false
	}
	dirs := strings.Split(filepath.ToSlash(filepath.Dir(rel)), "/")
	return slices.Contains(dirs, "docs")
}

func matchAny(globs []string, path string) bool {
	for _, g := range globs {
		if ok, _ := doublestar.Match(g, path); ok {
			return true
		}
	}
	return false
}

// gitIgnored asks git (read-only) which of paths are ignored in repo root.
// Outside a git repository nothing is considered ignored.
func gitIgnored(ctx context.Context, root string, paths []string) map[string]bool {
	out := map[string]bool{}
	if len(paths) == 0 {
		return out
	}
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", "-C", root, "check-ignore", "--stdin", "-z")
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0")
	cmd.Stdin = strings.NewReader(strings.Join(paths, "\x00") + "\x00")
	res, _ := cmd.Output() // exit 1 means "nothing ignored"
	for _, p := range bytes.Split(res, []byte{0}) {
		if len(p) > 0 {
			out[string(p)] = true
		}
	}
	return out
}
