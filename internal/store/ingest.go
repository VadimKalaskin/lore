package store

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/store/dbq"
)

// Cursor returns the sync_state cursor of source, or "" when there is none.
func (s *Store) Cursor(ctx context.Context, source string) (string, error) {
	c, err := s.q.GetCursor(ctx, source)
	if errors.Is(err, pgx.ErrNoRows) {
		return "", nil
	}
	if err != nil {
		return "", mapErr("get cursor "+source, err)
	}
	return c, nil
}

// SetCursor stores the sync_state cursor of source.
func (s *Store) SetCursor(ctx context.Context, source, cursor string) error {
	return mapErr("set cursor "+source, s.q.SetCursor(ctx, dbq.SetCursorParams{Source: source, Cursor: cursor}))
}

// IncrementCounter atomically increments an integer counter kept in
// sync_state under source and returns the new value.
func (s *Store) IncrementCounter(ctx context.Context, source string) (int, error) {
	n, err := s.q.IncrementCounter(ctx, source)
	if err != nil {
		return 0, mapErr("increment "+source, err)
	}
	return int(n), nil
}

// Job is one ingest_jobs row.
type Job struct {
	ID       int64
	Type     string
	Payload  json.RawMessage
	Attempts int
}

// EnqueueJob adds a job; runAfter zero means now.
func (s *Store) EnqueueJob(ctx context.Context, typ string, payload json.RawMessage, runAfter time.Time) (int64, error) {
	var ra *time.Time
	if !runAfter.IsZero() {
		ra = &runAfter
	}
	id, err := s.q.EnqueueJob(ctx, dbq.EnqueueJobParams{Type: typ, Payload: payload, RunAfter: ra})
	if err != nil {
		return 0, mapErr("enqueue "+typ, err)
	}
	return id, nil
}

// PendingJobs counts queued or running jobs of typ whose payload contains
// the given JSON object (used to avoid enqueuing the same work twice).
func (s *Store) PendingJobs(ctx context.Context, typ string, payloadSubset json.RawMessage) (int, error) {
	n, err := s.q.CountPendingJobs(ctx, dbq.CountPendingJobsParams{Type: typ, Payload: payloadSubset})
	if err != nil {
		return 0, mapErr("count jobs", err)
	}
	return int(n), nil
}

// ClaimJob marks the next ready job of types (in priority order) running.
// It returns ErrNotFound when the queue is empty.
func (s *Store) ClaimJob(ctx context.Context, types []string) (Job, error) {
	j, err := s.q.ClaimJob(ctx, types)
	if err != nil {
		return Job{}, mapErr("claim job", err)
	}
	return Job{ID: j.ID, Type: j.Type, Payload: j.Payload, Attempts: int(j.Attempts)}, nil
}

// FinishJob marks a job done.
func (s *Store) FinishJob(ctx context.Context, id int64) error {
	return mapErr("finish job", s.q.FinishJob(ctx, id))
}

// RetryJob re-queues a job after a failed attempt.
func (s *Store) RetryJob(ctx context.Context, id int64, cause error, runAfter time.Time) error {
	msg := cause.Error()
	return mapErr("retry job", s.q.RetryJob(ctx, dbq.RetryJobParams{ID: id, LastError: &msg, RunAfter: runAfter}))
}

// DeferJob re-queues a job without counting the attempt.
func (s *Store) DeferJob(ctx context.Context, id int64, runAfter time.Time) error {
	return mapErr("defer job", s.q.DeferJob(ctx, dbq.DeferJobParams{ID: id, RunAfter: runAfter}))
}

// FailJob marks a job permanently failed.
func (s *Store) FailJob(ctx context.Context, id int64, cause error) error {
	msg := cause.Error()
	return mapErr("fail job", s.q.FailJob(ctx, dbq.FailJobParams{ID: id, LastError: &msg}))
}

// RequeueStaleJobs puts jobs that have been running since before `before`
// back into the queue and returns how many there were.
func (s *Store) RequeueStaleJobs(ctx context.Context, before time.Time) (int, error) {
	n, err := s.q.RequeueStaleJobs(ctx, before)
	if err != nil {
		return 0, mapErr("requeue stale jobs", err)
	}
	return int(n), nil
}

// CommitByHash returns a commit node by its full hash.
func (s *Store) CommitByHash(ctx context.Context, hash string) (domain.Node, error) {
	r, err := s.q.GetCommitByHash(ctx, hash)
	if err != nil {
		return domain.Node{}, mapErr("commit "+hash, err)
	}
	return toNode(r), nil
}

// TicketByKey returns a ticket node by its key (ACME-306).
func (s *Store) TicketByKey(ctx context.Context, key string) (domain.Node, error) {
	r, err := s.q.GetTicketByKey(ctx, key)
	if err != nil {
		return domain.Node{}, mapErr("ticket "+key, err)
	}
	return toNode(r), nil
}

// Drafts returns the review queue, oldest first.
func (s *Store) Drafts(ctx context.Context, limit int) ([]domain.Node, error) {
	rows, err := s.q.ListDrafts(ctx, int32(limit))
	if err != nil {
		return nil, mapErr("list drafts", err)
	}
	return toNodes(rows), nil
}

// CountDrafts returns the size of the review queue.
func (s *Store) CountDrafts(ctx context.Context) (int, error) {
	n, err := s.q.CountDrafts(ctx)
	if err != nil {
		return 0, mapErr("count drafts", err)
	}
	return int(n), nil
}

// Quote is a stored evidence quote with the status and project of its node.
type Quote struct {
	Evidence  string
	Status    domain.Status
	ProjectID *uuid.UUID
}

// Evidence returns every non-empty evidence quote stored on any node.
func (s *Store) Evidence(ctx context.Context) ([]Quote, error) {
	rows, err := s.q.ListEvidence(ctx)
	if err != nil {
		return nil, mapErr("list evidence", err)
	}
	out := make([]Quote, len(rows))
	for i, r := range rows {
		out[i] = Quote{Evidence: r.Evidence, Status: domain.Status(r.Status), ProjectID: r.ProjectID}
	}
	return out, nil
}

// DerivedFrom returns the source nodes id was derived from.
func (s *Store) DerivedFrom(ctx context.Context, id uuid.UUID) ([]domain.Node, error) {
	rows, err := s.q.DerivedFromSources(ctx, id)
	if err != nil {
		return nil, mapErr(fmt.Sprintf("sources of %s", id), err)
	}
	return toNodes(rows), nil
}

// FailedJob is a job that ran out of attempts or failed permanently.
type FailedJob = dbq.ListFailedJobsRow

// FailedJobs returns failed jobs, latest first, at most limit.
func (s *Store) FailedJobs(ctx context.Context, limit int) ([]FailedJob, error) {
	rows, err := s.q.ListFailedJobs(ctx, int32(limit))
	return rows, mapErr("failed jobs", err)
}

// RetryFailedJobs re-queues failed jobs with a fresh attempt budget: the
// given ids, or every failed job when ids is empty.
func (s *Store) RetryFailedJobs(ctx context.Context, ids []int64) (int, error) {
	if len(ids) == 0 {
		ids = nil
	}
	n, err := s.q.RetryFailedJobs(ctx, ids)
	return int(n), mapErr("retry failed jobs", err)
}

// DeleteFailedJobs forgets failed jobs: the given ids, or every failed job
// when ids is empty.
func (s *Store) DeleteFailedJobs(ctx context.Context, ids []int64) (int, error) {
	if len(ids) == 0 {
		ids = nil
	}
	n, err := s.q.DeleteFailedJobs(ctx, ids)
	return int(n), mapErr("delete failed jobs", err)
}
