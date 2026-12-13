// Package service holds the business operations shared by MCP, REST and the
// CLI: scope resolution, writes with versioning, convention resolution and
// the context bundle. Transports stay thin and never touch SQL.
package service

import (
	"errors"
	"fmt"
	"sync"
	"time"

	"github.com/VadimKalaskin/lore/internal/embed"
	"github.com/VadimKalaskin/lore/internal/search"
	"github.com/VadimKalaskin/lore/internal/store"
)

// Actor identifies who performs a write; it ends up in created_by/changed_by.
type Actor string

// ActorUser is a human using the CLI or UI.
const ActorUser Actor = "user"

// AgentActor returns the actor for an MCP agent working in a project.
func AgentActor(projectSlug string) Actor {
	if projectSlug == "" {
		projectSlug = "unknown"
	}
	return Actor("agent:" + projectSlug)
}

// ErrInvalid marks errors caused by bad input; transports show the message
// to the caller so it can fix the request.
var ErrInvalid = errors.New("invalid input")

// ErrNotFound and ErrConflict tag ErrInvalid errors whose cause is a missing
// node or a state that does not allow the operation (REST maps them to 404
// and 409). The tag does not change the message.
var (
	ErrNotFound = errors.New("not found")
	ErrConflict = errors.New("conflict")
)

type taggedError struct {
	err, tag error
}

func (e *taggedError) Error() string   { return e.err.Error() }
func (e *taggedError) Unwrap() []error { return []error{e.err, e.tag} }

func tagged(err, tag error) error { return &taggedError{err: err, tag: tag} }

func invalid(format string, args ...any) error {
	return fmt.Errorf("%w: %s", ErrInvalid, fmt.Sprintf(format, args...))
}

// Service is the application core.
type Service struct {
	workMu sync.Mutex
	st     *store.Store
	search *search.Searcher
	emb    embed.Embedder
	now    func() time.Time

	// Reported by the Health screen (WithExtractor).
	extractorKind  string
	extractorLimit int
	reviewer       ReviewerInfo

	// Last background probe results (SetComponentState).
	probeMu sync.RWMutex
	probes  map[string]ComponentState
}

// Option configures a Service.
type Option func(*Service)

// WithClock overrides time.Now (tests).
func WithClock(now func() time.Time) Option { return func(s *Service) { s.now = now } }

// WithEmbedder enables vector search and vector dedup. Without it search
// is full-text only and every response is degraded.
func WithEmbedder(e embed.Embedder) Option { return func(s *Service) { s.emb = e } }

// New creates a Service over a store.
func New(st *store.Store, opts ...Option) *Service {
	s := &Service{st: st, now: time.Now}
	for _, o := range opts {
		o(s)
	}
	s.search = search.New(st, s.emb, s.now)
	return s
}

// Store exposes the underlying store (doctor, importers).
func (s *Service) Store() *store.Store { return s.st }
