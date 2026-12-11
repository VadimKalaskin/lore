package main

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"time"

	"github.com/VadimKalaskin/lore/internal/config"
	"github.com/VadimKalaskin/lore/internal/doctor"
	"github.com/VadimKalaskin/lore/internal/service"
)

// Probe intervals: Ollama is a cheap HTTP call; the claude_cli check starts a
// process, so the extractor is probed less often.
const (
	ollamaProbeEvery    = 30 * time.Second
	extractorProbeEvery = 5 * time.Minute
	probeTimeout        = 5 * time.Second
)

// componentProbe runs a doctor check periodically and stores the result in
// the service, so /health reports ok/down instead of a permanent "unknown".
type componentProbe struct {
	name  string
	every time.Duration
	check doctor.Check
}

// healthProbes lists the probes for the configured components; disabled ones
// (no Ollama URL, the noop extractor or reviewer) are skipped and stay
// "disabled".
func healthProbes(cfg config.Config, ollamaEnabled bool) []componentProbe {
	var out []componentProbe
	if ollamaEnabled {
		client := &http.Client{Timeout: probeTimeout}
		out = append(out, componentProbe{service.ComponentOllama, ollamaProbeEvery, doctor.OllamaCheck(cfg.Ollama, client)})
	}
	if cfg.Extractor.Type != config.ExtractorNoop {
		out = append(out, componentProbe{service.ComponentExtractor, extractorProbeEvery, doctor.ExtractorCheck(cfg.Extractor)})
	}
	if cfg.Reviewer.Enabled() {
		out = append(out, componentProbe{service.ComponentReviewer, extractorProbeEvery, doctor.ReviewerCheck(cfg.Reviewer)})
	}
	return out
}

// runProbes starts one goroutine per probe; each runs at once, then on its
// interval until ctx is done. State changes are logged.
func runProbes(ctx context.Context, svc *service.Service, probes []componentProbe, log *slog.Logger) {
	for _, p := range probes {
		go func() {
			t := time.NewTicker(p.every)
			defer t.Stop()
			for {
				probeOnce(ctx, svc, p, log)
				select {
				case <-ctx.Done():
					return
				case <-t.C:
				}
			}
		}()
	}
}

func probeOnce(ctx context.Context, svc *service.Service, p componentProbe, log *slog.Logger) {
	pctx, cancel := context.WithTimeout(ctx, probeTimeout)
	defer cancel()
	status, detail := p.check.Run(pctx)
	if ctx.Err() != nil {
		return
	}
	st := service.ComponentState{State: service.StateDown, Detail: firstLine(detail), CheckedAt: time.Now()}
	if status == doctor.OK {
		st.State = service.StateOK
	}
	if prev, ok := svc.Component(p.name); !ok || prev.State != st.State {
		log.Info("component state", "component", p.name, "state", st.State, "detail", st.Detail)
	}
	svc.SetComponentState(p.name, st)
}

func firstLine(s string) string {
	if i := strings.IndexByte(s, '\n'); i >= 0 {
		return s[:i]
	}
	return s
}
