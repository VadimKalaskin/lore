// Package queue runs background jobs from ingest_jobs (extract_session,
// import_doc, …): claim, dispatch to a handler, retry with backoff.
package queue

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/VadimKalaskin/lore/internal/store"
)

// Job types.
const (
	TypeExtractSession = "extract_session"
	TypeImportDoc      = "import_doc"
)

// Handler processes one job. Returning a *DeferError re-queues the job
// without counting the attempt; Permanent errors fail it right away; any
// other error is retried with backoff.
type Handler func(ctx context.Context, j store.Job) error

// DeferError postpones a job until Until (e.g. a daily limit was reached).
type DeferError struct {
	Until  time.Time
	Reason string
}

func (e *DeferError) Error() string {
	return fmt.Sprintf("deferred until %s: %s", e.Until.Format(time.RFC3339), e.Reason)
}

type permanentError struct{ err error }

func (e permanentError) Error() string { return e.err.Error() }
func (e permanentError) Unwrap() error { return e.err }

// Permanent marks an error that retrying cannot fix.
func Permanent(err error) error {
	if err == nil {
		return nil
	}
	return permanentError{err}
}

// Defaults of a Worker.
const (
	DefaultPoll        = 5 * time.Second
	DefaultMaxAttempts = 5
	// staleAfter is how long a job may stay running before a new worker
	// assumes its previous owner died. Extraction runs take minutes.
	staleAfter = 30 * time.Minute
)

// Worker dispatches jobs to handlers registered per type.
type Worker struct {
	st          *store.Store
	log         *slog.Logger
	handlers    map[string]Handler
	order       []string
	idle        []func(context.Context)
	Poll        time.Duration
	MaxAttempts int
	now         func() time.Time
}

// New creates a worker; handlers registered first get priority.
func New(st *store.Store, log *slog.Logger) *Worker {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Worker{st: st, log: log, handlers: map[string]Handler{}, Poll: DefaultPoll,
		MaxAttempts: DefaultMaxAttempts, now: time.Now}
}

// Handle registers the handler of a job type.
func (w *Worker) Handle(typ string, h Handler) {
	if _, ok := w.handlers[typ]; !ok {
		w.order = append(w.order, typ)
	}
	w.handlers[typ] = h
}

// OnPoll registers a function called before every poll (e.g. draining the
// hook spool directory into the queue).
func (w *Worker) OnPoll(fn func(context.Context)) { w.idle = append(w.idle, fn) }

// Enqueue adds a job with a JSON payload.
func Enqueue(ctx context.Context, st *store.Store, typ string, payload any) (int64, error) {
	raw, err := json.Marshal(payload)
	if err != nil {
		return 0, fmt.Errorf("encode %s payload: %w", typ, err)
	}
	return st.EnqueueJob(ctx, typ, raw, time.Time{})
}

// RunOnce processes at most one ready job. It reports whether a job was found.
func (w *Worker) RunOnce(ctx context.Context) (bool, error) {
	if len(w.order) == 0 {
		return false, nil
	}
	j, err := w.st.ClaimJob(ctx, w.order)
	if errors.Is(err, store.ErrNotFound) {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	start := w.now()
	herr := w.call(ctx, j)
	log := w.log.With("job", j.ID, "type", j.Type, "attempt", j.Attempts, "ms", time.Since(start).Milliseconds())
	var def *DeferError
	var perm permanentError
	if herr != nil && ctx.Err() != nil {
		// The worker is stopping (daemon restart, laptop shutdown): the
		// handler was interrupted, not wrong. Put the job back without
		// counting the attempt; the store call must outlive ctx.
		log.Info("job interrupted, re-queued", "err", herr.Error())
		return true, w.st.DeferJob(context.WithoutCancel(ctx), j.ID, w.now())
	}
	switch {
	case herr == nil:
		log.Info("job done")
		// The work is done even if the worker is stopping: record it, or the
		// stale-job requeue would run it again.
		return true, w.st.FinishJob(context.WithoutCancel(ctx), j.ID)
	case errors.As(herr, &def):
		log.Info("job deferred", "until", def.Until, "reason", def.Reason)
		return true, w.st.DeferJob(ctx, j.ID, def.Until)
	case errors.As(herr, &perm), j.Attempts >= w.MaxAttempts:
		log.Warn("job failed", "err", herr.Error())
		return true, w.st.FailJob(ctx, j.ID, herr)
	default:
		backoff := time.Minute << (j.Attempts - 1)
		log.Warn("job will be retried", "err", herr.Error(), "in", backoff.String())
		return true, w.st.RetryJob(ctx, j.ID, herr, w.now().Add(backoff))
	}
}

// call runs the handler and turns a panic into an error so that one bad
// input cannot kill the daemon.
func (w *Worker) call(ctx context.Context, j store.Job) (err error) {
	h, ok := w.handlers[j.Type]
	if !ok {
		return Permanent(fmt.Errorf("no handler for job type %q", j.Type))
	}
	defer func() {
		if r := recover(); r != nil {
			err = fmt.Errorf("handler panic: %v", r)
		}
	}()
	return h(ctx, j)
}

// Drain processes ready jobs until the queue has none left (or ctx ends)
// and returns how many it handled.
func (w *Worker) Drain(ctx context.Context) (int, error) {
	for _, fn := range w.idle {
		fn(ctx)
	}
	n := 0
	for ctx.Err() == nil {
		ok, err := w.RunOnce(ctx)
		if err != nil {
			return n, err
		}
		if !ok {
			return n, nil
		}
		n++
	}
	return n, ctx.Err()
}

// Run polls the queue until ctx is cancelled. Errors are logged, not returned.
func (w *Worker) Run(ctx context.Context) {
	if n, err := w.st.RequeueStaleJobs(ctx, w.now().Add(-staleAfter)); err != nil {
		w.log.Warn("requeue stale jobs", "err", err.Error())
	} else if n > 0 {
		w.log.Info("requeued stale jobs", "n", n)
	}
	t := time.NewTicker(w.Poll)
	defer t.Stop()
	for {
		if _, err := w.Drain(ctx); err != nil && ctx.Err() == nil {
			w.log.Warn("queue", "err", err.Error())
		}
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

// NextMidnight returns the start of the next local day after t; daily limits
// defer work until then.
func NextMidnight(t time.Time) time.Time {
	y, m, d := t.Date()
	return time.Date(y, m, d+1, 0, 0, 0, 0, t.Location())
}
