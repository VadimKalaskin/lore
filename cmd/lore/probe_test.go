package main

import (
	"context"
	"io"
	"log/slog"
	"testing"
	"time"

	"github.com/VadimKalaskin/lore/internal/config"
	"github.com/VadimKalaskin/lore/internal/doctor"
	"github.com/VadimKalaskin/lore/internal/service"
)

func TestProbeOnceRecordsState(t *testing.T) {
	svc := service.New(nil, service.WithExtractor("claude_cli", 30))
	log := slog.New(slog.NewTextHandler(io.Discard, nil))
	if got := svc.ExtractorState(); got != service.StateUnknown {
		t.Fatalf("before probe = %s", got)
	}

	down := componentProbe{service.ComponentExtractor, time.Minute, doctor.Check{Name: "x",
		Run: func(context.Context) (doctor.Status, string) { return doctor.Warn, "claude not found\ninstall hint" }}}
	probeOnce(context.Background(), svc, down, log)
	st, ok := svc.Component(service.ComponentExtractor)
	if !ok || st.State != service.StateDown || st.Detail != "claude not found" || st.CheckedAt.IsZero() {
		t.Fatalf("down probe = %+v %v", st, ok)
	}
	if svc.ExtractorState() != service.StateDown {
		t.Fatalf("state = %s", svc.ExtractorState())
	}

	up := down
	up.check.Run = func(context.Context) (doctor.Status, string) { return doctor.OK, "claude 2.1" }
	probeOnce(context.Background(), svc, up, log)
	if svc.ExtractorState() != service.StateOK {
		t.Fatalf("state after recovery = %s", svc.ExtractorState())
	}
}

func TestProbeIgnoresCancelledRun(t *testing.T) {
	svc := service.New(nil)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	p := componentProbe{service.ComponentOllama, time.Minute, doctor.Check{Name: "x",
		Run: func(context.Context) (doctor.Status, string) { return doctor.Warn, "context canceled" }}}
	probeOnce(ctx, svc, p, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if _, ok := svc.Component(service.ComponentOllama); ok {
		t.Fatal("a probe cut short by shutdown must not record down")
	}
}

func TestHealthProbesSkipDisabled(t *testing.T) {
	cfg := config.Default()
	if got := len(healthProbes(cfg, true)); got != 3 {
		t.Fatalf("probes = %d, want ollama + extractor + reviewer", got)
	}
	cfg.Extractor.Type = config.ExtractorNoop
	cfg.Reviewer.Type = config.ExtractorNoop
	if got := healthProbes(cfg, false); len(got) != 0 {
		t.Fatalf("probes = %+v, want none", got)
	}
	// Disabled components stay "disabled", never "unknown".
	svc := service.New(nil, service.WithExtractor("noop", 0))
	if svc.OllamaState() != service.StateDisabled || svc.ExtractorState() != service.StateDisabled {
		t.Fatalf("states = %s %s", svc.OllamaState(), svc.ExtractorState())
	}
}
