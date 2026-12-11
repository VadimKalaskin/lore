package reviewer

import (
	"cmp"
	"context"
	"math/rand/v2"
	"slices"
	"time"

	"github.com/VadimKalaskin/lore/internal/service"
)

// Eval thresholds at which precision is reported (to choose auto_threshold).
var EvalThresholds = []float64{0.7, 0.8, 0.9, 0.95}

// EvalOptions selects the closed drafts to replay.
type EvalOptions struct {
	Limit int       // default 60
	Since time.Time // only drafts created since (zero = all)
	Seed  uint64    // sample seed (0 = 1): the same seed picks the same drafts
	// OnCase is called after each draft.
	OnCase func(i, n int, c EvalCase)
}

// EvalCase is one replayed draft.
type EvalCase struct {
	DraftID    string  `json:"draft_id"`
	Kind       string  `json:"kind"`
	Title      string  `json:"title"`
	Human      string  `json:"human"`
	Predicted  string  `json:"predicted"`
	Confidence float64 `json:"confidence"`
	Reason     string  `json:"reason"`
	Error      string  `json:"error,omitempty"`
	Seconds    float64 `json:"seconds"`
}

// ThresholdStat is the precision of one auto-eligible verdict at a threshold.
type ThresholdStat struct {
	Threshold float64 `json:"threshold"`
	Verdict   string  `json:"verdict"`
	// Predicted is the number of predictions at or above the threshold,
	// Correct those matching the human outcome.
	Predicted int     `json:"predicted"`
	Correct   int     `json:"correct"`
	Precision float64 `json:"precision"`
	// WrongApproved counts predictions whose draft the human approved:
	// good knowledge auto mode would have thrown away.
	WrongApproved int `json:"wrong_approved"`
	// Coverage is Predicted over all cases of this verdict's human class.
	Coverage float64 `json:"coverage"`
}

// EvalReport is the result of replaying the reviewer on past decisions.
type EvalReport struct {
	Cases  []EvalCase                `json:"cases"`
	Matrix map[string]map[string]int `json:"matrix"` // human → predicted → n
	// Accuracy is the share of cases whose verdict equals the human one;
	// PerHuman is that share per human outcome (recall).
	Accuracy  float64            `json:"accuracy"`
	PerHuman  map[string]float64 `json:"per_human"`
	Precision map[string]float64 `json:"precision"` // per predicted verdict
	// Coverage is the share of cases with a decisive verdict (not
	// needs_human and no error).
	Coverage   float64         `json:"coverage"`
	Thresholds []ThresholdStat `json:"thresholds"`
	Errors     int             `json:"errors"`
	Pool       map[string]int  `json:"pool"` // closed drafts available per outcome
}

// HumanOutcomes and PredictedColumns order the confusion matrix.
var (
	HumanOutcomes    = []string{service.OutcomeApprove, service.OutcomeReject, service.OutcomeMerge}
	PredictedColumns = []string{service.VerdictApprove, service.VerdictReject, service.VerdictMerge,
		service.VerdictRescope, service.VerdictNeedsHuman, "error"}
)

// Sample picks a balanced sample of closed drafts: about the same number
// per human outcome, the shortfall of a small class filled from the others.
func Sample(history []service.ClosedDraft, limit int, since time.Time, seed uint64) []service.ClosedDraft {
	if limit <= 0 {
		limit = 60
	}
	if seed == 0 {
		seed = 1
	}
	by := map[string][]service.ClosedDraft{}
	for _, c := range history {
		if c.Draft.CreatedAt.Before(since) {
			continue
		}
		by[c.Outcome] = append(by[c.Outcome], c)
	}
	rng := rand.New(rand.NewPCG(seed, seed^0x9e3779b97f4a7c15))
	for _, o := range HumanOutcomes {
		list := by[o]
		slices.SortFunc(list, func(a, b service.ClosedDraft) int { return cmp.Compare(a.Draft.ID.String(), b.Draft.ID.String()) })
		rng.Shuffle(len(list), func(i, j int) { list[i], list[j] = list[j], list[i] })
	}
	var out []service.ClosedDraft
	taken := map[string]int{}
	for len(out) < limit {
		added := false
		for _, o := range HumanOutcomes {
			if taken[o] < len(by[o]) && len(out) < limit {
				out = append(out, by[o][taken[o]])
				taken[o]++
				added = true
			}
		}
		if !added {
			break
		}
	}
	return out
}

// Eval replays the reviewer on past human decisions without writing
// anything: each draft is judged as it was proposed, with the graph and the
// decision history as they were when it was created (the draft itself and
// anything newer are hidden), and the verdict is compared with the human
// outcome.
func Eval(ctx context.Context, r *Reviewer, opt EvalOptions) (EvalReport, error) {
	history, err := r.Svc.ClosedDrafts(ctx, time.Time{})
	if err != nil {
		return EvalReport{}, err
	}
	rep := EvalReport{Pool: map[string]int{}}
	for _, c := range history {
		rep.Pool[c.Outcome]++
	}
	sample := Sample(history, opt.Limit, opt.Since, opt.Seed)
	for i, c := range sample {
		if ctx.Err() != nil {
			return rep, ctx.Err()
		}
		start := time.Now()
		j, err := r.Judge(ctx, c.Draft, history, c.Draft.CreatedAt)
		ec := EvalCase{DraftID: c.Draft.ID.String(), Kind: string(c.Draft.Kind), Title: c.Draft.Title, Human: c.Outcome,
			Seconds: time.Since(start).Round(100 * time.Millisecond).Seconds()}
		if err != nil {
			ec.Predicted, ec.Error = "error", err.Error()
		} else {
			ec.Predicted, ec.Confidence, ec.Reason = j.Suggestion.Verdict, j.Suggestion.Confidence, j.Suggestion.Reason
		}
		rep.Cases = append(rep.Cases, ec)
		if opt.OnCase != nil {
			opt.OnCase(i+1, len(sample), ec)
		}
	}
	rep.compute()
	return rep, nil
}

// Score fills the metrics of a report from its cases (exported for tests
// and for re-scoring saved cases).
func Score(cases []EvalCase) EvalReport {
	rep := EvalReport{Cases: cases}
	rep.compute()
	return rep
}

func (rep *EvalReport) compute() {
	rep.Matrix = map[string]map[string]int{}
	rep.PerHuman = map[string]float64{}
	rep.Precision = map[string]float64{}
	rep.Errors = 0
	humanN := map[string]int{}
	predN := map[string]int{}
	correctBy := map[string]int{}
	correct, decisive := 0, 0
	for _, c := range rep.Cases {
		if rep.Matrix[c.Human] == nil {
			rep.Matrix[c.Human] = map[string]int{}
		}
		rep.Matrix[c.Human][c.Predicted]++
		humanN[c.Human]++
		predN[c.Predicted]++
		if c.Predicted == "error" {
			rep.Errors++
		}
		if c.Predicted != "error" && c.Predicted != service.VerdictNeedsHuman {
			decisive++
		}
		if c.Predicted == c.Human {
			correct++
			correctBy[c.Human]++
		}
	}
	if n := len(rep.Cases); n > 0 {
		rep.Accuracy = round3(float64(correct) / float64(n))
		rep.Coverage = round3(float64(decisive) / float64(n))
	}
	for h, n := range humanN {
		rep.PerHuman[h] = round3(float64(correctBy[h]) / float64(n))
	}
	for p, n := range predN {
		if p == "error" || p == service.VerdictNeedsHuman || p == service.VerdictRescope {
			continue
		}
		rep.Precision[p] = round3(float64(correctBy[p]) / float64(n))
	}
	rep.Thresholds = nil
	for _, t := range EvalThresholds {
		for _, v := range []string{service.VerdictReject, service.VerdictMerge, "reject+merge"} {
			s := ThresholdStat{Threshold: t, Verdict: v}
			classN := 0
			for _, c := range rep.Cases {
				isV := c.Predicted == v || (v == "reject+merge" && (c.Predicted == service.VerdictReject || c.Predicted == service.VerdictMerge))
				inClass := c.Human == v || (v == "reject+merge" && (c.Human == service.OutcomeReject || c.Human == service.OutcomeMerge))
				if inClass {
					classN++
				}
				if !isV || c.Confidence < t {
					continue
				}
				s.Predicted++
				// Rejecting a draft the human merged (or vice versa) still
				// closes a draft the human closed: for the combined row both
				// count as correct.
				if c.Predicted == c.Human || (v == "reject+merge" && inClass) {
					s.Correct++
				}
				if c.Human == service.OutcomeApprove {
					s.WrongApproved++
				}
			}
			if s.Predicted > 0 {
				s.Precision = round3(float64(s.Correct) / float64(s.Predicted))
			}
			if classN > 0 {
				s.Coverage = round3(float64(s.Correct) / float64(classN))
			}
			rep.Thresholds = append(rep.Thresholds, s)
		}
	}
}

func round3(f float64) float64 { return float64(int(f*1000+0.5)) / 1000 }
