// Package hooks implements the Claude Code hooks `lore hook session-start`
// and `lore hook session-end`. Hooks must never break or slow down Claude
// Code: every failure ends in empty output and exit code 0 (S6).
package hooks

import (
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"os"
	"time"
)

// EnvIngest is set for `claude -p` runs started by the extractor; hooks
// exit immediately under it to avoid recursion.
const EnvIngest = "LORE_INGEST"

// SessionStartTimeout is the hard budget of the SessionStart hook.
const SessionStartTimeout = 1500 * time.Millisecond

const maxStdin = 1 << 20

// Input is the subset of the hook JSON Claude Code writes to stdin.
type Input struct {
	SessionID      string `json:"session_id"`
	TranscriptPath string `json:"transcript_path"`
	CWD            string `json:"cwd"`
	HookEventName  string `json:"hook_event_name"`
	Source         string `json:"source"`
}

// SessionStart reads the hook input and prints the session context fetched
// from the daemon at baseURL. It returns an error only for logging; callers
// must still exit 0. The whole call, including reading stdin, is bounded by
// timeout.
func SessionStart(ctx context.Context, stdin io.Reader, stdout io.Writer, baseURL string, timeout time.Duration) error {
	if os.Getenv(EnvIngest) != "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()

	in, err := readInput(ctx, stdin)
	if err != nil {
		return err
	}
	if in.CWD == "" {
		return fmt.Errorf("hook input has no cwd")
	}

	u := baseURL + "/api/v1/session-context?cwd=" + url.QueryEscape(in.CWD)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u, nil)
	if err != nil {
		return err
	}
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return fmt.Errorf("daemon unavailable: %w", err)
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("daemon returned %s", resp.Status)
	}
	var out struct {
		Markdown string `json:"markdown"`
	}
	if err := json.NewDecoder(io.LimitReader(resp.Body, maxStdin)).Decode(&out); err != nil {
		return fmt.Errorf("decode session context: %w", err)
	}
	if out.Markdown == "" {
		return nil
	}
	_, err = io.WriteString(stdout, out.Markdown)
	return err
}

// SessionEndTimeout is the budget of the SessionEnd hook (< 200 ms).
const SessionEndTimeout = 180 * time.Millisecond

// Enqueuer stores a SessionEnd job; it must honour ctx's deadline.
type Enqueuer func(ctx context.Context, in Input) error

// SessionEnd reads the hook input and hands it to enqueue, then returns:
// extraction runs later in the daemon's worker, never inside the hook.
func SessionEnd(ctx context.Context, stdin io.Reader, enqueue Enqueuer) error {
	if os.Getenv(EnvIngest) != "" {
		return nil
	}
	ctx, cancel := context.WithTimeout(ctx, SessionEndTimeout)
	defer cancel()
	in, err := readInput(ctx, stdin)
	if err != nil {
		return err
	}
	if in.TranscriptPath == "" {
		return fmt.Errorf("hook input has no transcript_path")
	}
	return enqueue(ctx, in)
}

// readInput decodes stdin but gives up when ctx expires, in case the parent
// never closes the pipe.
func readInput(ctx context.Context, stdin io.Reader) (Input, error) {
	type result struct {
		in  Input
		err error
	}
	ch := make(chan result, 1)
	go func() {
		var in Input
		err := json.NewDecoder(io.LimitReader(stdin, maxStdin)).Decode(&in)
		if err != nil {
			err = fmt.Errorf("decode hook input: %w", err)
		}
		ch <- result{in, err}
	}()
	select {
	case r := <-ch:
		return r.in, r.err
	case <-ctx.Done():
		return Input{}, fmt.Errorf("read hook input: %w", ctx.Err())
	}
}
