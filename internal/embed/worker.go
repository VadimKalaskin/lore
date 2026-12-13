package embed

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"time"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/store"
)

// Worker defaults.
const (
	DefaultBatch       = 16
	DefaultIdle        = 2 * time.Second
	DefaultMaxBackoff  = 30 * time.Second
	DefaultCallTimeout = 2 * time.Minute
	// maxAttempts is how many times one node may fail with a non-transport
	// error before it is marked failed.
	maxAttempts = 3
	// minShrinkRunes is the shortest text the worker still halves when the
	// model rejects it; shorter rejected texts count as a failed attempt.
	minShrinkRunes = 500
)

// Worker fills embeddings of pending nodes (embedding_status = 'pending').
// It is the backfill too: existing nodes start pending.
type Worker struct {
	st          *store.Store
	emb         Embedder
	log         *slog.Logger
	batch       int
	idle        time.Duration
	maxBackoff  time.Duration
	callTimeout time.Duration
	kick        chan struct{}
	attempts    map[itemKey]int
}

type itemKey struct {
	id      uuid.UUID
	version int
}

// NewWorker creates a worker. log may be nil.
func NewWorker(st *store.Store, emb Embedder, log *slog.Logger) *Worker {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}
	return &Worker{
		st: st, emb: emb, log: log, batch: DefaultBatch, idle: DefaultIdle,
		maxBackoff: DefaultMaxBackoff, callTimeout: DefaultCallTimeout,
		kick: make(chan struct{}, 1), attempts: map[itemKey]int{},
	}
}

// SetIntervals overrides the idle poll interval and the maximum backoff (tests).
func (w *Worker) SetIntervals(idle, maxBackoff time.Duration) {
	w.idle, w.maxBackoff = idle, maxBackoff
}

// Kick wakes the worker before its next poll (non-blocking).
func (w *Worker) Kick() {
	select {
	case w.kick <- struct{}{}:
	default:
	}
}

// Stats summarises one Drain.
type Stats struct {
	Done    int `json:"done"`
	Failed  int `json:"failed"`
	Skipped int `json:"skipped"` // changed while embedding; picked up again
}

// Run processes pending nodes until ctx is done. Embedder outages pause it
// with exponential backoff; they are logged once per outage.
func (w *Worker) Run(ctx context.Context) {
	backoff := time.Duration(0)
	down := false
	for {
		st, err := w.step(ctx)
		var wait time.Duration
		switch {
		case ctx.Err() != nil:
			return
		case errors.Is(err, ErrUnavailable):
			if !down {
				w.log.Warn("embeddings paused: embedder unavailable", "err", err.Error())
				down = true
			}
			backoff = min(max(2*backoff, w.idle), w.maxBackoff)
			wait = backoff
		case err != nil:
			w.log.Error("embed worker", "err", err.Error())
			backoff = min(max(2*backoff, w.idle), w.maxBackoff)
			wait = backoff
		default:
			if down {
				w.log.Info("embeddings resumed")
				down = false
			}
			backoff = 0
			if st.Done+st.Failed+st.Skipped > 0 {
				w.log.Debug("embedded", "done", st.Done, "failed", st.Failed, "skipped", st.Skipped)
				continue // more may be waiting
			}
			wait = w.idle
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-w.kick:
			t.Stop()
		case <-t.C:
		}
	}
}

// Drain processes pending nodes until none are left and returns totals. It
// stops with ErrUnavailable if the embedder goes away.
func (w *Worker) Drain(ctx context.Context, progress func(Stats)) (Stats, error) {
	var total Stats
	for {
		st, err := w.step(ctx)
		total.Done += st.Done
		total.Failed += st.Failed
		total.Skipped += st.Skipped
		if err != nil {
			return total, err
		}
		if progress != nil {
			progress(total)
		}
		if st.Done+st.Failed == 0 {
			// Nothing pending, or only nodes that changed under us: those
			// are pending again and the next step would take them, but a
			// node edited in a loop must not make Drain spin forever.
			return total, nil
		}
	}
}

// step embeds one batch of pending nodes.
func (w *Worker) step(ctx context.Context) (Stats, error) {
	var st Stats
	items, err := w.st.PendingEmbeddings(ctx, w.batch)
	if err != nil || len(items) == 0 {
		return st, err
	}
	texts := make([]string, len(items))
	for i, it := range items {
		texts[i] = Text(it.Title, it.Body, it.Attrs)
	}
	// Let the bridge prioritize live queries over background indexing.
	ctx = context.WithValue(ctx, backgroundKey{}, true)
	vecs, err := w.embed(ctx, texts)
	if errors.Is(err, ErrUnavailable) || ctx.Err() != nil {
		return st, err
	}
	if err != nil {
		// Some input in the batch is bad: go one by one to find it.
		return w.oneByOne(ctx, items, texts)
	}
	for i, it := range items {
		if err := w.save(ctx, it, vecs[i], &st); err != nil {
			return st, err
		}
	}
	return st, nil
}

func (w *Worker) oneByOne(ctx context.Context, items []store.EmbedItem, texts []string) (Stats, error) {
	var st Stats
	for i, it := range items {
		vecs, err := w.embedOne(ctx, texts[i])
		switch {
		case errors.Is(err, ErrUnavailable) || ctx.Err() != nil:
			return st, err
		case err != nil:
			key := itemKey{it.ID, it.Version}
			w.attempts[key]++
			if w.attempts[key] < maxAttempts {
				continue
			}
			delete(w.attempts, key)
			w.log.Warn("embedding failed", "id", it.ID.String(), "err", err.Error())
			if err := w.st.MarkEmbeddingFailed(ctx, it.ID, it.Version); err != nil {
				return st, err
			}
			st.Failed++
		default:
			if err := w.save(ctx, it, vecs[0], &st); err != nil {
				return st, err
			}
		}
	}
	return st, nil
}

// embedOne embeds a single text, halving it while the model rejects it.
// MaxTextRunes alone is not enough: tokens per rune vary a lot between
// texts, and Ollama ignores truncate for bge-m3 (413 "input length exceeds
// the context length"). The opening of a text matters most for search.
func (w *Worker) embedOne(ctx context.Context, text string) ([][]float32, error) {
	for {
		vecs, err := w.embed(ctx, []string{text})
		r := []rune(text)
		if !errors.Is(err, ErrRejected) || len(r) <= minShrinkRunes {
			return vecs, err
		}
		text = string(r[:len(r)/2])
	}
}

func (w *Worker) embed(ctx context.Context, texts []string) ([][]float32, error) {
	ctx, cancel := context.WithTimeout(ctx, w.callTimeout)
	defer cancel()
	vecs, err := w.emb.Embed(ctx, texts)
	if err == nil && len(vecs) != len(texts) {
		err = fmt.Errorf("%w: got %d vectors for %d texts", ErrUnavailable, len(vecs), len(texts))
	}
	return vecs, err
}

func (w *Worker) save(ctx context.Context, it store.EmbedItem, vec []float32, st *Stats) error {
	ok, err := w.st.SetEmbedding(ctx, it.ID, it.Version, vec)
	if err != nil {
		return err
	}
	delete(w.attempts, itemKey{it.ID, it.Version})
	if ok {
		st.Done++
	} else {
		st.Skipped++
	}
	return nil
}

// SetBatchSize limits the background request size. Call before Run or Drain.
func (w *Worker) SetBatchSize(size int) { w.batch = max(1, min(DefaultBatch, size)) }
