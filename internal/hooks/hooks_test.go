package hooks

import (
	"bytes"
	"context"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"
)

const input = `{"session_id":"s1","cwd":"/Users/x/code/acme-api","hook_event_name":"SessionStart","source":"startup"}`

func TestSessionStartPrintsMarkdown(t *testing.T) {
	var gotCWD string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		gotCWD = r.URL.Query().Get("cwd")
		_, _ = w.Write([]byte(`{"markdown":"# Lore context\n- rule\n"}`))
	}))
	defer srv.Close()

	var out bytes.Buffer
	if err := SessionStart(context.Background(), strings.NewReader(input), &out, srv.URL, time.Second); err != nil {
		t.Fatal(err)
	}
	if gotCWD != "/Users/x/code/acme-api" || out.String() != "# Lore context\n- rule\n" {
		t.Fatalf("cwd %q, out %q", gotCWD, out.String())
	}
}

func TestSessionStartDaemonDown(t *testing.T) {
	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	addr := ln.Addr().String()
	ln.Close() // nothing listens there now

	var out bytes.Buffer
	start := time.Now()
	err = SessionStart(context.Background(), strings.NewReader(input), &out, "http://"+addr, SessionStartTimeout)
	if err == nil || out.Len() != 0 {
		t.Fatalf("err %v, out %q", err, out.String())
	}
	if d := time.Since(start); d > 500*time.Millisecond {
		t.Fatalf("refused connection took %s", d)
	}
}

func TestSessionStartHungDaemonTimesOut(t *testing.T) {
	release := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		select {
		case <-release:
		case <-r.Context().Done():
		}
	}))
	defer srv.Close()
	defer close(release)

	var out bytes.Buffer
	start := time.Now()
	err := SessionStart(context.Background(), strings.NewReader(input), &out, srv.URL, 300*time.Millisecond)
	d := time.Since(start)
	if err == nil || out.Len() != 0 || d < 250*time.Millisecond || d > time.Second {
		t.Fatalf("err %v, out %q, took %s", err, out.String(), d)
	}
}

func TestSessionStartStdinNeverCloses(t *testing.T) {
	r, w := io.Pipe()
	defer w.Close()
	start := time.Now()
	err := SessionStart(context.Background(), r, io.Discard, "http://127.0.0.1:1", 200*time.Millisecond)
	if err == nil || time.Since(start) > time.Second {
		t.Fatalf("err %v after %s", err, time.Since(start))
	}
}

func TestSessionStartIngestGuard(t *testing.T) {
	t.Setenv(EnvIngest, "1")
	called := false
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { called = true }))
	defer srv.Close()
	if err := SessionStart(context.Background(), strings.NewReader(input), io.Discard, srv.URL, time.Second); err != nil || called {
		t.Fatalf("err %v, called %v", err, called)
	}
	if err := SessionEnd(context.Background(), strings.NewReader("garbage"), func(context.Context, Input) error {
		t.Fatal("enqueue called under LORE_INGEST")
		return nil
	}); err != nil {
		t.Fatalf("session-end under LORE_INGEST must be a no-op: %v", err)
	}
}

func TestSessionStartEmptyMarkdownPrintsNothing(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		_, _ = w.Write([]byte(`{"markdown":""}`))
	}))
	defer srv.Close()
	var out bytes.Buffer
	if err := SessionStart(context.Background(), strings.NewReader(input), &out, srv.URL, time.Second); err != nil || out.Len() != 0 {
		t.Fatalf("err %v out %q", err, out.String())
	}
}

func TestSessionEndEnqueuesAndReturnsFast(t *testing.T) {
	var got Input
	start := time.Now()
	err := SessionEnd(context.Background(), strings.NewReader(`{"session_id":"s1","transcript_path":"/t/s1.jsonl","cwd":"/repo"}`),
		func(ctx context.Context, in Input) error {
			if _, ok := ctx.Deadline(); !ok {
				t.Error("enqueue must get a deadline")
			}
			got = in
			return nil
		})
	if err != nil || got.TranscriptPath != "/t/s1.jsonl" || got.CWD != "/repo" || got.SessionID != "s1" {
		t.Fatalf("err %v, got %+v", err, got)
	}
	if d := time.Since(start); d > 200*time.Millisecond {
		t.Fatalf("session-end took %v", d)
	}
	if err := SessionEnd(context.Background(), strings.NewReader(`{"cwd":"/repo"}`), func(context.Context, Input) error {
		t.Fatal("no transcript, no enqueue")
		return nil
	}); err == nil {
		t.Fatal("missing transcript_path must be reported")
	}
	// A stuck stdin cannot hold the hook beyond its budget.
	r, w := io.Pipe()
	defer w.Close()
	start = time.Now()
	if err := SessionEnd(context.Background(), r, func(context.Context, Input) error { return nil }); err == nil {
		t.Fatal("stuck stdin must time out")
	}
	if d := time.Since(start); d > 300*time.Millisecond {
		t.Fatalf("stuck stdin held the hook for %v", d)
	}
}
