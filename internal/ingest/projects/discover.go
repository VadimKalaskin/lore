// Package projects discovers git repositories under the configured roots.
// It only reads the filesystem and runs read-only git commands (never fetch).
package projects

import (
	"context"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/bmatcuk/doublestar/v4"

	"github.com/VadimKalaskin/lore/internal/gitpath"
)

// Repo is a discovered repository; one Repo may map to several paths when
// clones share a remote.
type Repo struct {
	Slug          string
	Paths         []string
	GitRemote     string
	Stack         []string
	DefaultBranch string
	Components    []Component
}

// Component is a service or module inside a repo.
type Component struct {
	Path  string // relative to the repo root, slash-separated
	Stack []string
}

// Options configure discovery.
type Options struct {
	Roots   []string
	Exclude []string
	// Components lists manual component paths per slug (config projects.<slug>.components).
	Components map[string][]string
}

// componentParents are directories whose children with a manifest are
// detected as components automatically.
var componentParents = []string{"src", "services", "apps", "packages", "cmd"}

// Discover finds repositories directly under each root (depth 1).
// Clones with the same remote are merged into one repo with several paths;
// other slug clashes get a "-<root>" suffix.
func Discover(ctx context.Context, opts Options) ([]Repo, error) {
	var repos []Repo
	bySlug := map[string]int{}
	for _, root := range opts.Roots {
		entries, err := os.ReadDir(root)
		if err != nil {
			if os.IsNotExist(err) {
				continue
			}
			return nil, fmt.Errorf("read root %s: %w", root, err)
		}
		for _, e := range entries {
			if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
				continue
			}
			dir := filepath.Join(root, e.Name())
			if excluded(opts.Exclude, dir) || !isGitRepo(dir) {
				continue
			}
			r := inspect(ctx, dir)
			if i, ok := bySlug[r.Slug]; ok {
				if repos[i].GitRemote != "" && repos[i].GitRemote == r.GitRemote {
					repos[i].Paths = append(repos[i].Paths, dir)
					continue
				}
				r.Slug = r.Slug + "-" + strings.ToLower(filepath.Base(root))
			}
			bySlug[r.Slug] = len(repos)
			repos = append(repos, r)
		}
	}
	for i := range repos {
		repos[i].Components = components(repos[i], opts)
	}
	slices.SortFunc(repos, func(a, b Repo) int { return strings.Compare(a.Slug, b.Slug) })
	return repos, nil
}

func excluded(globs []string, path string) bool {
	for _, g := range globs {
		if ok, _ := doublestar.Match(g, path); ok {
			return true
		}
		if ok, _ := doublestar.Match(g, path+"/"); ok {
			return true
		}
	}
	return false
}

// isGitRepo reports whether dir is a repository of its own. A linked
// worktree is not: it belongs to the project of its main checkout.
func isGitRepo(dir string) bool {
	_, err := os.Stat(filepath.Join(dir, ".git"))
	return err == nil && !gitpath.IsLinkedWorktree(dir)
}

func inspect(ctx context.Context, dir string) Repo {
	r := Repo{Slug: slugify(filepath.Base(dir)), Paths: []string{dir}, Stack: Stack(dir)}
	r.GitRemote = git(ctx, dir, "config", "--get", "remote.origin.url")
	if head := git(ctx, dir, "symbolic-ref", "-q", "--short", "refs/remotes/origin/HEAD"); head != "" {
		r.DefaultBranch = strings.TrimPrefix(head, "origin/")
	} else {
		// No remote HEAD: prefer a conventional local branch over whatever
		// happens to be checked out.
		for _, b := range []string{"main", "master"} {
			if git(ctx, dir, "rev-parse", "--verify", "-q", "refs/heads/"+b) != "" {
				r.DefaultBranch = b
				break
			}
		}
		if r.DefaultBranch == "" {
			r.DefaultBranch = git(ctx, dir, "branch", "--show-current")
		}
	}
	return r
}

func components(r Repo, opts Options) []Component {
	seen := map[string]bool{}
	var out []Component
	add := func(root, rel string) {
		rel = filepath.ToSlash(filepath.Clean(rel))
		if seen[rel] {
			return
		}
		full := filepath.Join(root, rel)
		if fi, err := os.Stat(full); err != nil || !fi.IsDir() {
			return
		}
		seen[rel] = true
		out = append(out, Component{Path: rel, Stack: Stack(full)})
	}
	for _, root := range r.Paths {
		for _, c := range opts.Components[r.Slug] {
			add(root, c)
		}
		for _, parent := range componentParents {
			entries, err := os.ReadDir(filepath.Join(root, parent))
			if err != nil {
				continue
			}
			for _, e := range entries {
				if !e.IsDir() || strings.HasPrefix(e.Name(), ".") {
					continue
				}
				rel := parent + "/" + e.Name()
				if excluded(opts.Exclude, filepath.Join(root, rel)) {
					continue
				}
				if len(Stack(filepath.Join(root, rel))) > 0 {
					add(root, rel)
				}
			}
		}
	}
	slices.SortFunc(out, func(a, b Component) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// Stack detects technologies from manifest files in dir.
func Stack(dir string) []string {
	has := func(name string) bool {
		_, err := os.Stat(filepath.Join(dir, name))
		return err == nil
	}
	var s []string
	if has("composer.json") {
		s = append(s, "php")
		if has("artisan") {
			s = append(s, "laravel")
		}
	}
	if has("go.mod") {
		s = append(s, "go")
	}
	if has("pubspec.yaml") {
		s = append(s, "dart", "flutter")
	}
	if has("package.json") {
		s = append(s, "node")
	}
	if has("Cargo.toml") {
		s = append(s, "rust")
	}
	if has("pyproject.toml") || has("requirements.txt") {
		s = append(s, "python")
	}
	return s
}

func slugify(name string) string {
	name = strings.ToLower(strings.TrimSpace(name))
	return strings.Map(func(r rune) rune {
		switch {
		case r >= 'a' && r <= 'z', r >= '0' && r <= '9', r == '-', r == '_', r == '.':
			return r
		}
		return '-'
	}, name)
}

// git runs a read-only git command and returns trimmed stdout ("" on error).
func git(ctx context.Context, dir string, args ...string) string {
	ctx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	cmd := exec.CommandContext(ctx, "git", append([]string{"-C", dir}, args...)...)
	cmd.Env = append(os.Environ(), "GIT_TERMINAL_PROMPT=0", "GIT_OPTIONAL_LOCKS=0")
	out, err := cmd.Output()
	if err != nil {
		return ""
	}
	return strings.TrimSpace(string(out))
}
