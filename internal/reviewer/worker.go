package reviewer

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strconv"
	"time"

	"github.com/VadimKalaskin/lore/internal/config"
	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/llm"
	"github.com/VadimKalaskin/lore/internal/service"
)

// DefaultEvery is how often the daemon looks for unjudged drafts.
const DefaultEvery = 2 * time.Minute

// defaultBatch bounds the drafts judged per tick.
const defaultBatch = 10

// ErrBudget reports that today's reviewer.daily_limit is spent.
var ErrBudget = errors.New("reviewer daily_limit reached")

// New builds the reviewer for cfg; it returns ErrNoModel for type noop.
func New(svc *service.Service, cfg config.ReviewerConfig) (*Reviewer, error) {
	if !cfg.Enabled() {
		return nil, ErrNoModel
	}
	c, err := llm.New(cfg.LLM())
	if err != nil {
		return nil, err
	}
	model := cfg.Model
	if model == "" {
		model = c.Name()
	}
	return &Reviewer{Svc: svc, LLM: c, Model: model}, nil
}

// Worker suggests verdicts for new drafts and, in auto mode, applies the
// confident reject/merge/rescope ones.
type Worker struct {
	Reviewer *Reviewer
	Cfg      config.ReviewerConfig
	Log      *slog.Logger
	Every    time.Duration
	Batch    int
	Now      func() time.Time
}

func (w *Worker) now() time.Time {
	if w.Now != nil {
		return w.Now()
	}
	return time.Now()
}

func (w *Worker) log() *slog.Logger {
	if w.Log != nil {
		return w.Log
	}
	return slog.New(slog.DiscardHandler)
}

// Run ticks until ctx is done: suggest for unjudged drafts (oldest first,
// within the daily budget), then in auto mode apply eligible suggestions.
func (w *Worker) Run(ctx context.Context) {
	every := w.Every
	if every <= 0 {
		every = DefaultEvery
	}
	t := time.NewTicker(every)
	defer t.Stop()
	for {
		w.tick(ctx)
		select {
		case <-ctx.Done():
			return
		case <-t.C:
		}
	}
}

func (w *Worker) tick(ctx context.Context) {
	batch := w.Batch
	if batch <= 0 {
		batch = defaultBatch
	}
	st, err := w.Suggest(ctx, SuggestOptions{Limit: batch})
	if err != nil && !errors.Is(err, ErrBudget) && ctx.Err() == nil {
		w.log().Warn("reviewer suggest", "err", err.Error())
	}
	if st.Judged > 0 {
		w.log().Info("reviewer suggestions", "judged", st.Judged, "failed", st.Failed, "verdicts", st.Verdicts)
	}
	if w.Cfg.Mode == config.ReviewerAuto && ctx.Err() == nil {
		res, err := w.Auto(ctx, 0)
		if err != nil && ctx.Err() == nil {
			w.log().Warn("reviewer auto", "err", err.Error())
		}
		for _, r := range res {
			if r.Err != nil {
				w.log().Warn("auto-review failed", "draft", r.DraftID, "verdict", r.Verdict, "err", r.Err.Error())
			} else {
				w.log().Info("auto-review applied", "draft", r.DraftID, "verdict", r.Verdict, "confidence", r.Confidence)
			}
		}
	}
}

// Reserve takes one model call from today's budget (counter
// review:count:<date>), or returns ErrBudget.
func (w *Worker) Reserve(ctx context.Context) error {
	if w.Cfg.DailyLimit <= 0 {
		return nil
	}
	st := w.Reviewer.Svc.Store()
	key := service.ReviewerCountKey(w.now())
	raw, err := st.Cursor(ctx, key)
	if err != nil {
		return err
	}
	if used, _ := strconv.Atoi(raw); used >= w.Cfg.DailyLimit {
		return fmt.Errorf("%w (%d)", ErrBudget, w.Cfg.DailyLimit)
	}
	n, err := st.IncrementCounter(ctx, key)
	if err != nil {
		return err
	}
	if n > w.Cfg.DailyLimit {
		return fmt.Errorf("%w (%d)", ErrBudget, w.Cfg.DailyLimit)
	}
	return nil
}

// SuggestOptions selects drafts for Suggest.
type SuggestOptions struct {
	Limit int
	// Drafts judges exactly these drafts (re-judging replaces the old
	// suggestion); empty = drafts without a suggestion, oldest first.
	Drafts []domain.Node
	// DryRun judges without storing anything or touching the budget.
	DryRun bool
	// OnResult is called after each draft.
	OnResult func(SuggestResult)
}

// SuggestResult is the outcome for one draft.
type SuggestResult struct {
	Draft      domain.Node
	Suggestion service.NewSuggestion
	Context    service.ReviewContext
	Err        error
}

// SuggestStats summarises a Suggest run.
type SuggestStats struct {
	Judged, Failed int
	Verdicts       map[string]int
}

// Suggest judges drafts and stores their suggestions.
func (w *Worker) Suggest(ctx context.Context, opt SuggestOptions) (SuggestStats, error) {
	st := SuggestStats{Verdicts: map[string]int{}}
	svc := w.Reviewer.Svc
	drafts := opt.Drafts
	if len(drafts) == 0 {
		limit := opt.Limit
		if limit <= 0 {
			limit = defaultBatch
		}
		var err error
		if drafts, err = svc.Store().DraftsWithoutSuggestion(ctx, limit); err != nil {
			return st, err
		}
	}
	if len(drafts) == 0 {
		return st, nil
	}
	history, err := svc.ClosedDrafts(ctx, time.Time{})
	if err != nil {
		return st, err
	}
	for _, d := range drafts {
		if ctx.Err() != nil {
			return st, ctx.Err()
		}
		if !opt.DryRun {
			if err := w.Reserve(ctx); err != nil {
				return st, err
			}
		}
		j, err := w.Reviewer.Judge(ctx, d, history, time.Time{})
		res := SuggestResult{Draft: d, Suggestion: j.Suggestion, Context: j.Context, Err: err}
		if err == nil && !opt.DryRun {
			res.Err = svc.SaveSuggestion(ctx, j.Suggestion)
		}
		if res.Err != nil {
			st.Failed++
		} else {
			st.Judged++
			st.Verdicts[j.Suggestion.Verdict]++
		}
		if opt.OnResult != nil {
			opt.OnResult(res)
		}
	}
	return st, nil
}

// AutoResult is one suggestion considered by Auto.
type AutoResult struct {
	DraftID    string
	Title      string
	Verdict    string
	Confidence float64
	Applied    bool
	Skipped    string // why it was not eligible
	Err        error
}

// Eligible reports whether auto mode may apply a suggestion: its verdict is
// in auto_actions (never approve) and its confidence reaches the threshold.
func Eligible(cfg config.ReviewerConfig, verdict string, confidence float64) (bool, string) {
	switch {
	case verdict == service.VerdictApprove:
		return false, "approve is never automatic"
	case verdict == service.VerdictNeedsHuman:
		return false, "needs a human"
	case !cfg.AutoAllowed(verdict):
		return false, verdict + " is not in auto_actions"
	case confidence < cfg.AutoThreshold:
		return false, fmt.Sprintf("confidence %.2f < %.2f", confidence, cfg.AutoThreshold)
	}
	return true, ""
}

// Auto applies every eligible open suggestion once (limit <= 0 = all), as
// the actor reviewer:<model> with reasons prefixed "auto-review: ". It never
// approves.
func (w *Worker) Auto(ctx context.Context, limit int) ([]AutoResult, error) {
	if limit <= 0 {
		limit = service.MaxBulk
	}
	svc := w.Reviewer.Svc
	pending, err := svc.Store().PendingSuggestions(ctx, limit)
	if err != nil {
		return nil, err
	}
	var out []AutoResult
	for _, sg := range pending {
		if ctx.Err() != nil {
			return out, ctx.Err()
		}
		r := AutoResult{DraftID: sg.DraftID.String(), Verdict: sg.Verdict, Confidence: float64(sg.Confidence)}
		ok, why := Eligible(w.Cfg, sg.Verdict, float64(sg.Confidence))
		if !ok {
			r.Skipped = why
			out = append(out, r)
			continue
		}
		model := sg.Model
		if model == "" {
			model = w.Reviewer.Model
		}
		_, r.Err = svc.ApplySuggestion(ctx, sg.DraftID, service.ApplyOptions{
			By: service.ReviewerActor(model), ReasonPrefix: service.AutoReasonPrefix,
		})
		r.Applied = r.Err == nil
		out = append(out, r)
	}
	return out, nil
}
