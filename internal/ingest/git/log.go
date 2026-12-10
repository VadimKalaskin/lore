// Package git reads commits from local repositories (read-only: no fetch,
// no hooks, no writes) and stores them as commit nodes
// linked to tickets and to the project or component they touch.
package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"strings"
	"time"
)

// Commit is one parsed `git log` entry.
type Commit struct {
	Hash        string
	Parents     []string
	Author      string
	CommittedAt time.Time
	Ref         string // ref the commit was reached from (--source), e.g. refs/heads/main
	Message     string
	Files       []string
}

// Merge reports a commit with more than one parent.
func (c Commit) Merge() bool { return len(c.Parents) > 1 }

// Subject is the first line of the message.
func (c Commit) Subject() string {
	s, _, _ := strings.Cut(strings.TrimSpace(c.Message), "\n")
	return strings.TrimSpace(s)
}

// Branch is Ref without the refs/heads/ or refs/remotes/ prefix.
func (c Commit) Branch() string {
	for _, p := range []string{"refs/heads/", "refs/remotes/", "refs/tags/"} {
		if b, ok := strings.CutPrefix(c.Ref, p); ok {
			return b
		}
	}
	return c.Ref
}

// gitCmd runs git read-only in repo: no optional locks (so a running
// editor/IDE is not disturbed), no prompts, no pager, unquoted paths.
func gitCmd(ctx context.Context, repo string, stdin string, args ...string) ([]byte, error) {
	full := append([]string{"-C", repo, "-c", "core.quotepath=off", "-c", "log.showSignature=false",
		"--no-pager"}, args...)
	cmd := exec.CommandContext(ctx, "git", full...)
	cmd.Env = append(os.Environ(), "GIT_OPTIONAL_LOCKS=0", "GIT_TERMINAL_PROMPT=0", "LC_ALL=C")
	if stdin != "" {
		cmd.Stdin = strings.NewReader(stdin)
	}
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("git %s: %w: %s", args[0], err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

// IsRepo reports whether dir is inside a git work tree.
func IsRepo(ctx context.Context, dir string) bool {
	out, err := gitCmd(ctx, dir, "", "rev-parse", "--is-inside-work-tree")
	return err == nil && strings.TrimSpace(string(out)) == "true"
}

// refArgs select every ref except the stash.
var refArgs = []string{"--exclude=refs/stash", "--all"}

// Tips returns the commit every ref (branches, remotes, tags, HEAD) points
// to, deduplicated and sorted by git. An empty repository has none.
func Tips(ctx context.Context, repo string) ([]string, error) {
	args := append([]string{"rev-list", "--no-walk"}, refArgs...)
	out, err := gitCmd(ctx, repo, "", args...)
	if err != nil {
		if strings.Contains(err.Error(), "bad revision") || strings.Contains(err.Error(), "unknown revision") {
			return nil, nil
		}
		return nil, err
	}
	return strings.Fields(string(out)), nil
}

// existing filters hashes down to commits that still exist (old tips may be
// gone after a rebase and gc).
func existing(ctx context.Context, repo string, hashes []string) ([]string, error) {
	if len(hashes) == 0 {
		return nil, nil
	}
	out, err := gitCmd(ctx, repo, strings.Join(hashes, "\n")+"\n", "cat-file", "--batch-check=%(objectname) %(objecttype)")
	if err != nil {
		return nil, err
	}
	var keep []string
	for _, line := range strings.Split(strings.TrimSpace(string(out)), "\n") {
		if h, typ, ok := strings.Cut(line, " "); ok && typ == "commit" {
			keep = append(keep, h)
		}
	}
	return keep, nil
}

const (
	recSep   = "\x1e"
	fieldSep = "\x1f"
	bodyEnd  = "\x1d"
)

// Log returns commits reachable from any ref but not from the commits in
// seen (the tips of the previous run), oldest first. since, when non-zero,
// limits a first run to recent history.
func Log(ctx context.Context, repo string, seen []string, since time.Time) ([]Commit, error) {
	seen, err := existing(ctx, repo, seen)
	if err != nil {
		return nil, err
	}
	args := []string{"log", "--reverse", "--source", "--no-color", "--no-renames", "--name-only", "--stdin",
		"--format=" + recSep + "%H" + fieldSep + "%P" + fieldSep + "%an" + fieldSep + "%cI" + fieldSep + "%S" + fieldSep + "%B" + bodyEnd}
	if !since.IsZero() {
		args = append(args, "--since="+since.Format(time.RFC3339))
	}
	args = append(args, refArgs...)
	var stdin strings.Builder
	for _, h := range seen {
		stdin.WriteString("^" + h + "\n")
	}
	if stdin.Len() == 0 {
		// --stdin with an empty stdin still works, but needs a reader.
		stdin.WriteString("\n")
	}
	out, err := gitCmd(ctx, repo, stdin.String(), args...)
	if err != nil {
		return nil, err
	}
	return parseLog(out)
}

func parseLog(out []byte) ([]Commit, error) {
	var commits []Commit
	for _, rec := range strings.Split(string(out), recSep) {
		if strings.TrimSpace(rec) == "" {
			continue
		}
		f := strings.SplitN(rec, fieldSep, 6)
		if len(f) != 6 {
			return nil, errors.New("unexpected git log record")
		}
		body, files, _ := strings.Cut(f[5], bodyEnd)
		at, err := time.Parse(time.RFC3339, f[3])
		if err != nil {
			return nil, fmt.Errorf("commit %s date: %w", f[0], err)
		}
		c := Commit{Hash: f[0], Parents: strings.Fields(f[1]), Author: f[2], CommittedAt: at, Ref: f[4],
			Message: strings.TrimSpace(body)}
		for _, line := range strings.Split(files, "\n") {
			if line = strings.TrimSpace(line); line != "" {
				c.Files = append(c.Files, line)
			}
		}
		commits = append(commits, c)
	}
	return commits, nil
}
