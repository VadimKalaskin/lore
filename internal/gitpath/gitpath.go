// Package gitpath maps paths inside linked git worktrees to the main
// checkout, so that a session started in a worktree (a sibling directory
// made by `git worktree add`, or Claude Code's .claude/worktrees/<name>)
// belongs to the repository's project.
package gitpath

import (
	"os"
	"path/filepath"
	"strings"
)

// claudeWorktrees is where Claude Code creates worktrees inside a repository.
const claudeWorktrees = "/.claude/worktrees/"

// IsLinkedWorktree reports whether dir is the root of a linked worktree: its
// .git is a file pointing into another repository's .git/worktrees.
func IsLinkedWorktree(dir string) bool {
	_, ok := mainRootOf(dir)
	return ok
}

// MainCheckout returns the path in the main checkout that corresponds to p
// when p lies inside a linked worktree, and reports whether it mapped. p must
// be absolute and clean. A worktree that no longer exists still maps when it
// lived under .claude/worktrees/ of its repository.
func MainCheckout(p string) (string, bool) {
	for dir := p; ; {
		if main, ok := mainRootOf(dir); ok {
			return join(main, p, dir), true
		}
		if fi, err := os.Stat(filepath.Join(dir, ".git")); err == nil {
			// A repository of its own: the main checkout, or a clone that
			// merely lives under .claude/worktrees/.
			if fi.IsDir() && strings.Contains(dir+"/", claudeWorktrees) {
				return p, false
			}
			break
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	if i := strings.Index(p, claudeWorktrees); i > 0 {
		repo := p[:i]
		rest := p[i+len(claudeWorktrees):]
		wt, _, _ := strings.Cut(rest, "/")
		if wt != "" {
			return join(repo, p, filepath.Join(repo, claudeWorktrees, wt)), true
		}
	}
	return p, false
}

// join maps p, which lies inside the worktree root wt, onto main.
func join(main, p, wt string) string {
	rel, err := filepath.Rel(wt, p)
	if err != nil || rel == "." {
		return main
	}
	return filepath.Join(main, rel)
}

// mainRootOf reads dir/.git as a worktree link ("gitdir: <repo>/.git/worktrees/<name>")
// and returns the main checkout root.
func mainRootOf(dir string) (string, bool) {
	raw, err := os.ReadFile(filepath.Join(dir, ".git"))
	if err != nil {
		return "", false // missing, or a directory: not a linked worktree
	}
	gitdir, ok := strings.CutPrefix(strings.TrimSpace(string(raw)), "gitdir:")
	if !ok {
		return "", false
	}
	gitdir = strings.TrimSpace(gitdir)
	if !filepath.IsAbs(gitdir) {
		gitdir = filepath.Join(dir, gitdir)
	}
	gitdir = filepath.Clean(gitdir)
	common := filepath.Dir(filepath.Dir(gitdir)) // <repo>/.git
	if filepath.Base(filepath.Dir(gitdir)) != "worktrees" || filepath.Base(common) != ".git" {
		return "", false // a submodule or a bare repository: not a checkout we can map
	}
	return filepath.Dir(common), true
}
