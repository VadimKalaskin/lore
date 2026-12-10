// Package doctor runs environment health checks for `lore doctor`.
package doctor

import (
	"context"
	"fmt"
	"io"
	"strings"
	"time"
)

// Status of a single check.
type Status string

// Check statuses. Only FAIL makes `lore doctor` exit non-zero: optional
// dependencies (Ollama, claude CLI) degrade gracefully by design (S6).
const (
	OK   Status = "OK"
	Warn Status = "WARN"
	Fail Status = "FAIL"
)

// Result is the outcome of one check.
type Result struct {
	Name   string
	Status Status
	Detail string
}

// Check is a named probe.
type Check struct {
	Name string
	Run  func(ctx context.Context) (Status, string)
}

// Run executes checks sequentially, each with its own timeout.
func Run(ctx context.Context, checks []Check, timeout time.Duration) []Result {
	out := make([]Result, 0, len(checks))
	for _, c := range checks {
		cctx, cancel := context.WithTimeout(ctx, timeout)
		st, detail := c.Run(cctx)
		cancel()
		out = append(out, Result{Name: c.Name, Status: st, Detail: detail})
	}
	return out
}

// Print writes a human-readable report and returns true if nothing failed.
func Print(w io.Writer, results []Result) bool {
	ok := true
	width := 0
	for _, r := range results {
		width = max(width, len(r.Name))
	}
	for _, r := range results {
		if r.Status == Fail {
			ok = false
		}
		detail := strings.ReplaceAll(r.Detail, "\n", "\n"+strings.Repeat(" ", width+9))
		fmt.Fprintf(w, "[%-4s] %-*s  %s\n", r.Status, width, r.Name, detail)
	}
	return ok
}
