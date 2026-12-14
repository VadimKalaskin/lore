package session

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/VadimKalaskin/lore/internal/extract"
	"github.com/VadimKalaskin/lore/internal/ingest"
	"github.com/VadimKalaskin/lore/internal/queue"
	"github.com/VadimKalaskin/lore/internal/redact"
	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/VadimKalaskin/lore/internal/store"
)

// Actor is created_by of session sources and drafts.
const Actor = "ingest:session"

// maxTranscriptBytes caps how much of a transcript is read.
const maxTranscriptBytes = 64 << 20

// Job is the extract_session payload written by the SessionEnd hook.
type Job struct {
	TranscriptPath string `json:"transcript_path"`
	CWD            string `json:"cwd"`
	SessionID      string `json:"session_id"`
}

// Handler processes extract_session jobs.
type Handler struct {
	Extraction *ingest.Extraction
	Redactor   *redact.Redactor
	MinTurns   int
	Log        *slog.Logger
}

// Outcome is what Process did with one transcript (for the CLI and tests).
type Outcome struct {
	Action string                `json:"action"` // extracted, unchanged, short, gone, deferred
	Turns  int                   `json:"turns"`
	Result service.ProposeResult `json:"result"`
}

// Handle implements queue.Handler.
func (h *Handler) Handle(ctx context.Context, j store.Job) error {
	var p Job
	if err := json.Unmarshal(j.Payload, &p); err != nil {
		return queue.Permanent(fmt.Errorf("decode payload: %w", err))
	}
	out, err := h.Process(ctx, p)
	if err != nil {
		return err
	}
	if h.Log != nil {
		h.Log.Info("session processed", "session", p.SessionID, "action", out.Action, "turns", out.Turns,
			"drafts", out.Result.Created, "repeated", out.Result.Repeated)
	}
	return nil
}

// Process extracts drafts from one transcript. Re-running an unchanged
// transcript does nothing; a transcript with fewer than MinTurns user
// prompts is skipped without storing anything.
func (h *Handler) Process(ctx context.Context, p Job) (Outcome, error) {
	path := filepath.Clean(p.TranscriptPath)
	if !filepath.IsAbs(path) || filepath.Ext(path) != ".jsonl" {
		return Outcome{}, queue.Permanent(fmt.Errorf("transcript_path %q must be an absolute .jsonl path", p.TranscriptPath))
	}
	raw, err := readCapped(path)
	if errors.Is(err, os.ErrNotExist) {
		// Scratch and temporary sessions are deleted soon after they end;
		// a transcript that is gone has nothing left to extract.
		return Outcome{Action: "gone"}, nil
	}
	if err != nil {
		return Outcome{}, err
	}
	sum := sha256.Sum256(raw)
	hash := hex.EncodeToString(sum[:])
	uri := "file://" + path
	svc := h.Extraction.Svc
	st := svc.Store()
	cursor := service.ExtractCursor(uri)
	if done, err := st.Cursor(ctx, cursor); err != nil {
		return Outcome{}, err
	} else if done == hash {
		return Outcome{Action: "unchanged"}, nil
	}

	c, err := Condense(raw)
	if err != nil {
		return Outcome{}, queue.Permanent(err)
	}
	out := Outcome{Turns: c.Turns}
	if c.Turns < h.MinTurns {
		out.Action = "short"
		return out, nil
	}
	if err := h.Extraction.Reserve(ctx); err != nil {
		return out, err
	}

	ref := ""
	if sc, err := svc.ResolveScope(ctx, p.CWD); err == nil && sc.Project != nil {
		ref = p.CWD
	}
	src, _, err := svc.RecordSource(ctx, service.SourceInput{
		URI: uri, Hash: hash, SourceType: "session", Title: sessionTitle(p, ref), Project: ref, Actor: Actor,
	})
	if err != nil {
		return out, err
	}
	red := h.Redactor
	if red == nil {
		red = redact.New()
	}
	text, _ := red.Text(c.Text())
	slug := svc.ProjectRefOf(ctx, src)
	drafts, err := h.Extraction.Extractor.Extract(ctx, extract.Input{SourceType: extract.SourceSession, URI: uri, Project: slug, Text: text})
	if err != nil {
		return out, err
	}
	out.Result, err = svc.ProposeDrafts(ctx, src, ref, drafts, Actor)
	if err != nil {
		return out, err
	}
	out.Action = "extracted"
	return out, st.SetCursor(ctx, cursor, hash)
}

func sessionTitle(p Job, ref string) string {
	id := p.SessionID
	if len(id) > 8 {
		id = id[:8]
	}
	if id == "" {
		id = strings.TrimSuffix(filepath.Base(p.TranscriptPath), ".jsonl")
	}
	t := "session " + id
	if ref != "" {
		t += " · " + filepath.Base(ref)
	}
	return t
}

func readCapped(path string) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	return io.ReadAll(io.LimitReader(f, maxTranscriptBytes))
}

// SpoolDir is where the SessionEnd hook leaves jobs when PostgreSQL is not
// reachable within its budget; the worker moves them into the queue.
func SpoolDir() (string, error) {
	dir, err := os.UserConfigDir()
	if err != nil {
		return "", err
	}
	return filepath.Join(dir, "lore", "spool"), nil
}

// WriteSpool stores a job file atomically in dir.
func WriteSpool(dir string, j Job) error {
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return err
	}
	raw, err := json.Marshal(j)
	if err != nil {
		return err
	}
	name := fmt.Sprintf("%d-%s.json", time.Now().UnixNano(), safeName(j.SessionID))
	tmp := filepath.Join(dir, "."+name)
	if err := os.WriteFile(tmp, raw, 0o600); err != nil {
		return err
	}
	return os.Rename(tmp, filepath.Join(dir, name))
}

// DrainSpool enqueues every spooled job and removes its file.
func DrainSpool(ctx context.Context, st *store.Store, dir string) (int, error) {
	entries, err := os.ReadDir(dir)
	if errors.Is(err, os.ErrNotExist) {
		return 0, nil
	}
	if err != nil {
		return 0, err
	}
	n := 0
	for _, e := range entries {
		if e.IsDir() || strings.HasPrefix(e.Name(), ".") || filepath.Ext(e.Name()) != ".json" {
			continue
		}
		p := filepath.Join(dir, e.Name())
		raw, err := os.ReadFile(p)
		if err != nil {
			return n, err
		}
		var j Job
		if json.Unmarshal(raw, &j) == nil && j.TranscriptPath != "" {
			if _, err := queue.Enqueue(ctx, st, queue.TypeExtractSession, j); err != nil {
				return n, err
			}
			n++
		}
		if err := os.Remove(p); err != nil {
			return n, err
		}
	}
	return n, nil
}

func safeName(s string) string {
	s = strings.Map(func(r rune) rune {
		if r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' || r == '-' {
			return r
		}
		return -1
	}, s)
	if len(s) > 40 {
		s = s[:40]
	}
	if s == "" {
		s = "session"
	}
	return s
}
