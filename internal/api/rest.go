package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"mime"
	"net/http"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5/pgconn"

	"github.com/VadimKalaskin/lore/internal/service"
	"github.com/VadimKalaskin/lore/internal/store"
)

// maxBody limits request bodies (docs/api.md).
const maxBody = 1 << 20

// apiError is the error envelope of every non-2xx API response.
type apiError struct {
	Code    string         `json:"code"`
	Message string         `json:"message"`
	Field   string         `json:"field,omitempty"`
	Details map[string]any `json:"details,omitempty"`
}

func writeError(w http.ResponseWriter, status int, e apiError) {
	writeJSON(w, status, map[string]apiError{"error": e})
}

// errorFor maps a service error to an HTTP status and envelope.
func errorFor(err error) (int, apiError) {
	e := apiError{Message: err.Error()}
	var fe service.FieldError
	if errors.As(err, &fe) {
		e.Field = fe.Field()
	}
	var vc *store.VersionConflictError
	var ce *pgconn.ConnectError
	var mbe *http.MaxBytesError
	switch {
	case errors.As(err, &vc):
		e.Code, e.Details = "version_conflict", map[string]any{"current_version": vc.Current}
		return http.StatusConflict, e
	case errors.Is(err, service.ErrNotFound):
		e.Code = "not_found"
		return http.StatusNotFound, e
	case errors.Is(err, service.ErrConflict):
		e.Code = "conflict"
		return http.StatusConflict, e
	case errors.As(err, &mbe):
		e.Code, e.Message = "payload_too_large", fmt.Sprintf("request body is larger than %d bytes", maxBody)
		return http.StatusRequestEntityTooLarge, e
	case errors.Is(err, service.ErrInvalid):
		e.Code = "invalid_input"
		return http.StatusBadRequest, e
	case errors.As(err, &ce):
		e.Code, e.Message = "unavailable", "database is unreachable"
		return http.StatusServiceUnavailable, e
	}
	e.Code, e.Message = "internal", "internal error; see the daemon log"
	return http.StatusInternalServerError, e
}

func (s *Server) fail(w http.ResponseWriter, r *http.Request, err error) {
	status, e := errorFor(err)
	if status >= 500 {
		s.log.Error("api", "method", r.Method, "path", r.URL.Path, "err", err)
	}
	writeError(w, status, e)
}

// badInput is an invalid_input error for a request parameter.
func badInput(field, format string, args ...any) error {
	return &inputError{field: field, msg: fmt.Sprintf(format, args...)}
}

type inputError struct{ field, msg string }

func (e *inputError) Error() string  { return service.ErrInvalid.Error() + ": " + e.msg }
func (e *inputError) Unwrap() error  { return service.ErrInvalid }
func (e *inputError) Field() string  { return e.field }
func (e *inputError) String() string { return e.msg }

// decode reads a JSON body strictly: unknown fields are errors.
func decode(r *http.Request, v any) error {
	body, err := io.ReadAll(r.Body)
	if err != nil {
		return err
	}
	if len(bytes.TrimSpace(body)) == 0 {
		body = []byte("{}")
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(v); err != nil {
		field := ""
		var ute *json.UnmarshalTypeError
		if errors.As(err, &ute) {
			field = ute.Field
		}
		if f, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
			field = strings.Trim(f, `"`)
		}
		return badInput(field, "request body: %v", err)
	}
	if dec.More() {
		return badInput("", "request body: trailing data after the JSON object")
	}
	return nil
}

// query helpers

type query struct{ r *http.Request }

// list returns a repeated or comma-separated parameter.
func (q query) list(name string) []string {
	var out []string
	for _, v := range q.r.URL.Query()[name] {
		for p := range strings.SplitSeq(v, ",") {
			if p = strings.TrimSpace(p); p != "" {
				out = append(out, p)
			}
		}
	}
	return out
}

func (q query) str(name string) string { return strings.TrimSpace(q.r.URL.Query().Get(name)) }

func (q query) boolean(name string, def bool) (bool, error) {
	v := q.str(name)
	if v == "" {
		return def, nil
	}
	b, err := strconv.ParseBool(v)
	if err != nil {
		return def, badInput(name, "%s must be true or false, got %q", name, v)
	}
	return b, nil
}

func (q query) integer(name string) (int, error) {
	v := q.str(name)
	if v == "" {
		return 0, nil
	}
	n, err := strconv.Atoi(v)
	if err != nil {
		return 0, badInput(name, "%s must be an integer, got %q", name, v)
	}
	return n, nil
}

func (q query) time(name string) (*time.Time, error) {
	v := q.str(name)
	if v == "" {
		return nil, nil
	}
	for _, layout := range []string{time.RFC3339Nano, time.DateOnly} {
		if t, err := time.Parse(layout, v); err == nil {
			return &t, nil
		}
	}
	return nil, badInput(name, "%s must be an RFC 3339 time or a YYYY-MM-DD date, got %q", name, v)
}

func pathID(r *http.Request, raw string) (uuid.UUID, error) {
	id, err := uuid.Parse(strings.TrimSpace(raw))
	if err != nil {
		return uuid.Nil, badInput("id", "id %q is not a UUID", raw)
	}
	return id, nil
}

// apiRoutes registers every /api/v1 endpoint (docs/api.md).
func (s *Server) apiRoutes() *http.ServeMux {
	m := http.NewServeMux()
	m.HandleFunc("GET /api/v1/health", s.health)
	m.HandleFunc("GET /api/v1/health/report", s.healthReport)
	m.HandleFunc("GET /api/v1/session-context", s.sessionContext)
	m.HandleFunc("GET /api/v1/meta", s.meta)
	m.HandleFunc("GET /api/v1/context", s.context)
	m.HandleFunc("GET /api/v1/conventions", s.conventions)
	m.HandleFunc("GET /api/v1/conventions/matrix", s.matrix)
	m.HandleFunc("GET /api/v1/search", s.search)
	m.HandleFunc("GET /api/v1/nodes", s.listNodes)
	m.HandleFunc("POST /api/v1/nodes", s.remember)
	m.HandleFunc("GET /api/v1/nodes/{id}", s.getNode)
	m.HandleFunc("PATCH /api/v1/nodes/{id}", s.updateNode)
	m.HandleFunc("POST /api/v1/nodes/{id}", s.nodeAction)
	m.HandleFunc("GET /api/v1/nodes/{id}/neighbors", s.neighbors)
	m.HandleFunc("GET /api/v1/nodes/{id}/history", s.history)
	m.HandleFunc("GET /api/v1/nodes/{id}/diff", s.diff)
	m.HandleFunc("POST /api/v1/drafts", s.propose)
	m.HandleFunc("GET /api/v1/graph", s.graph)
	m.HandleFunc("GET /api/v1/timeline", s.timeline)
	m.HandleFunc("GET /api/v1/review", s.review)
	m.HandleFunc("POST /api/v1/review/{id}", s.reviewAction)
	m.HandleFunc("GET /api/v1/review/auto", s.autoReviewHistory)
	m.HandleFunc("POST /api/v1/drafts/{id}/suggestion/apply", s.applySuggestion)
	m.HandleFunc("POST /api/v1/drafts/{id}/suggestion/dismiss", s.dismissSuggestion)
	m.HandleFunc("POST /api/v1/drafts/{id}/reopen", s.reopenDraft)
	m.HandleFunc("POST /api/v1/review:approve", s.bulk(true))
	m.HandleFunc("POST /api/v1/review:reject", s.bulk(false))
	m.HandleFunc("GET /api/v1/projects", s.projects)
	m.HandleFunc("GET /api/v1/projects/map", s.projectsMap)
	m.HandleFunc("GET /api/v1/plans", s.plans)
	m.HandleFunc("GET /api/v1/commitments", s.commitments)
	m.HandleFunc("GET /api/v1/activity", s.activity)
	return m
}

var writeMethods = []string{http.MethodPost, http.MethodPatch, http.MethodPut, http.MethodDelete}

// apiHandler routes /api/ requests: JSON 404/405 for unknown routes,
// 415 for writes without a JSON body, the body limit and no-store caching.
func (s *Server) apiHandler(m *http.ServeMux) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Cache-Control", "no-store")
		// Handler only finds the route; ServeHTTP below also sets path values.
		_, pattern := m.Handler(r)
		if pattern == "" {
			var allowed []string
			for _, method := range []string{http.MethodGet, http.MethodPost, http.MethodPatch} {
				probe := r.Clone(r.Context())
				probe.Method = method
				if _, p := m.Handler(probe); p != "" {
					allowed = append(allowed, method)
				}
			}
			if len(allowed) > 0 {
				w.Header().Set("Allow", strings.Join(allowed, ", "))
				writeError(w, http.StatusMethodNotAllowed, apiError{Code: "method_not_allowed",
					Message: fmt.Sprintf("%s is not allowed on %s; use %s", r.Method, r.URL.Path, strings.Join(allowed, ", "))})
				return
			}
			writeError(w, http.StatusNotFound, apiError{Code: "not_found", Message: "no API endpoint " + r.URL.Path})
			return
		}
		if slices.Contains(writeMethods, r.Method) {
			mt, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
			if err != nil || mt != "application/json" {
				writeError(w, http.StatusUnsupportedMediaType, apiError{Code: "unsupported_media_type",
					Message: "writes need Content-Type: application/json"})
				return
			}
			r.Body = http.MaxBytesReader(w, r.Body, maxBody)
		}
		m.ServeHTTP(w, r)
	})
}

// ---- MCP mirror ----

func (s *Server) context(w http.ResponseWriter, r *http.Request) {
	q := query{r}
	maxTokens, err := q.integer("max_tokens")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if q.str("project") == "" {
		s.fail(w, r, badInput("project", "project is required (slug or absolute path)"))
		return
	}
	res, err := s.svc.Context(r.Context(), service.ContextInput{
		Project: q.str("project"), Task: q.str("task"), Paths: q.list("paths"), MaxTokens: maxTokens, Detail: q.str("detail"),
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) conventions(w http.ResponseWriter, r *http.Request) {
	q := query{r}
	if q.str("project") == "" {
		s.fail(w, r, badInput("project", "project is required (slug or absolute path)"))
		return
	}
	res, err := s.svc.Conventions(r.Context(), q.str("project"), q.str("category"), q.str("path"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) search(w http.ResponseWriter, r *http.Request) {
	q := query{r}
	in := service.SearchInput{Query: q.str("query"), Project: q.str("project"), Kinds: q.list("kinds")}
	if in.Query == "" {
		s.fail(w, r, badInput("query", "query is required"))
		return
	}
	var err error
	if in.IncludeInactive, err = q.boolean("include_inactive", false); err != nil {
		s.fail(w, r, err)
		return
	}
	if in.ProjectOnly, err = q.boolean("project_only", false); err != nil {
		s.fail(w, r, err)
		return
	}
	if in.Limit, err = q.integer("limit"); err != nil {
		s.fail(w, r, err)
		return
	}
	since, err := q.time("since")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if since != nil {
		in.Since = *since
	}
	in.Statuses = q.list("statuses")
	res, err := s.svc.Search(r.Context(), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) getNode(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	q := query{r}
	withEdges, err := q.boolean("with_edges", true)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	withHistory, err := q.boolean("with_history", false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	v, err := s.svc.Get(r.Context(), id, withEdges, withHistory)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, v)
}

func (s *Server) neighbors(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	q := query{r}
	depth, err := q.integer("depth")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	g, err := s.svc.Neighbors(r.Context(), id, q.list("edge_types"), depth)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, g)
}

type linkBody struct {
	Type string `json:"type"`
	ToID string `json:"to_id"`
}

// rememberBody is the lore_remember input plus REST tags.
type rememberBody struct {
	Kind     string          `json:"kind"`
	Title    string          `json:"title"`
	Body     string          `json:"body"`
	Summary  string          `json:"summary"`
	Project  string          `json:"project"`
	Attrs    json.RawMessage `json:"attrs"`
	Tags     []string        `json:"tags"`
	Links    []linkBody      `json:"links"`
	Force    bool            `json:"force"`
	UpdateOf *string         `json:"update_of"`
	Evidence string          `json:"evidence"`
}

func (b rememberBody) input() service.WriteInput {
	in := service.WriteInput{
		Kind: b.Kind, Title: b.Title, Body: b.Body, Summary: b.Summary, Project: b.Project, Tags: b.Tags,
		Force: b.Force, Evidence: b.Evidence,
	}
	if len(b.Attrs) > 0 && string(b.Attrs) != "null" {
		in.Attrs = b.Attrs
	}
	if b.UpdateOf != nil {
		in.UpdateOf = *b.UpdateOf
	}
	for _, l := range b.Links {
		in.Links = append(in.Links, service.LinkInput{Type: l.Type, ToID: l.ToID})
	}
	return in
}

func (s *Server) remember(w http.ResponseWriter, r *http.Request) {
	var b rememberBody
	if err := decode(r, &b); err != nil {
		s.fail(w, r, err)
		return
	}
	if b.Evidence != "" {
		s.fail(w, r, badInput("evidence", "evidence belongs to drafts; POST /api/v1/drafts"))
		return
	}
	res, err := s.svc.Remember(r.Context(), b.input(), service.ActorUser)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	switch {
	case res.ID == nil:
		writeJSON(w, http.StatusOK, res)
	case b.UpdateOf != nil && *b.UpdateOf != "":
		writeJSON(w, http.StatusOK, res)
	default:
		w.Header().Set("Location", "/api/v1/nodes/"+res.ID.String())
		writeJSON(w, http.StatusCreated, res)
	}
}

func (s *Server) propose(w http.ResponseWriter, r *http.Request) {
	var b rememberBody
	if err := decode(r, &b); err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.svc.Propose(r.Context(), b.input(), service.ActorUser)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	w.Header().Set("Location", "/api/v1/nodes/"+res.ID.String())
	writeJSON(w, http.StatusCreated, res)
}

type updateBody struct {
	Patch           json.RawMessage `json:"patch"`
	Reason          string          `json:"reason"`
	ExpectedVersion int             `json:"expected_version"`
}

func (s *Server) updateNode(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var b updateBody
	if err := decode(r, &b); err != nil {
		s.fail(w, r, err)
		return
	}
	p, err := service.DecodePatch(b.Patch)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	n, err := s.svc.UpdateVersion(r.Context(), id, p, b.Reason, b.ExpectedVersion, service.ActorUser)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, service.UpdateOut{ID: n.ID, Version: n.Version, Status: n.Status})
}

// splitAction splits "<id>:<verb>" (Go patterns cannot end a wildcard
// segment with a literal, docs/api.md).
func splitAction(raw string) (string, string) {
	id, verb, _ := strings.Cut(raw, ":")
	return id, verb
}

type supersedeBody struct {
	New             rememberBody `json:"new"`
	Reason          string       `json:"reason"`
	ExpectedVersion int          `json:"expected_version"`
}

type archiveBody struct {
	Reason          string `json:"reason"`
	ExpectedVersion int    `json:"expected_version"`
}

func (s *Server) nodeAction(w http.ResponseWriter, r *http.Request) {
	rawID, verb := splitAction(r.PathValue("id"))
	id, err := pathID(r, rawID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	switch verb {
	case "supersede":
		var b supersedeBody
		if err := decode(r, &b); err != nil {
			s.fail(w, r, err)
			return
		}
		n, err := s.svc.SupersedeVersion(r.Context(), id, b.New.input(), b.Reason, b.ExpectedVersion, service.ActorUser)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		w.Header().Set("Location", "/api/v1/nodes/"+n.ID.String())
		writeJSON(w, http.StatusCreated, map[string]uuid.UUID{"new_id": n.ID})
	case "archive":
		var b archiveBody
		if err := decode(r, &b); err != nil {
			s.fail(w, r, err)
			return
		}
		out, err := s.svc.Archive(r.Context(), id, b.Reason, b.ExpectedVersion, service.ActorUser)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, out)
	default:
		writeError(w, http.StatusNotFound, apiError{Code: "not_found", Message: fmt.Sprintf("unknown node action %q; use :supersede or :archive", verb)})
	}
}

// ---- nodes ----

func (s *Server) listNodes(w http.ResponseWriter, r *http.Request) {
	q := query{r}
	in := service.ListInput{Kinds: q.list("kinds"), Project: q.str("project"), Statuses: q.list("statuses"),
		Sort: q.str("sort"), Cursor: q.str("cursor")}
	var err error
	if in.ProjectOnly, err = q.boolean("project_only", false); err == nil {
		if in.UpdatedBefore, err = q.time("updated_before"); err == nil {
			if in.UpdatedAfter, err = q.time("updated_after"); err == nil {
				if in.StaleDays, err = q.integer("stale_days"); err == nil {
					in.Limit, err = q.integer("limit")
				}
			}
		}
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	page, err := s.svc.ListNodes(r.Context(), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) history(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	q := query{r}
	limit, err := q.integer("limit")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	snaps, err := q.boolean("with_snapshots", false)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	page, err := s.svc.HistoryPage(r.Context(), id, limit, q.str("cursor"), snaps)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, page)
}

func (s *Server) diff(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	q := query{r}
	from, err := q.integer("from")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	to, err := q.integer("to")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	d, err := s.svc.DiffVersions(r.Context(), id, from, to)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, d)
}

// ---- graph, timeline ----

func (s *Server) graph(w http.ResponseWriter, r *http.Request) {
	q := query{r}
	in := service.GraphInput{Focus: q.str("focus"), Project: q.str("project"), Kinds: q.list("kinds"),
		EdgeTypes: q.list("edge_types"), Statuses: q.list("statuses")}
	var err error
	if in.Depth, err = q.integer("depth"); err == nil {
		if in.Limit, err = q.integer("limit"); err == nil {
			in.IncludeGlobal, err = q.boolean("include_global", false)
		}
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	g, err := s.svc.GraphView(r.Context(), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, g)
}

func (s *Server) timeline(w http.ResponseWriter, r *http.Request) {
	q := query{r}
	in := service.TimelineInput{Projects: q.list("projects"), Kinds: q.list("kinds"), Commits: q.str("commits")}
	var err error
	if in.From, err = q.time("from"); err == nil {
		if in.To, err = q.time("to"); err == nil {
			if in.IncludeInactive, err = q.boolean("include_inactive", false); err == nil {
				if in.IncludeMerges, err = q.boolean("include_merges", false); err == nil {
					in.Limit, err = q.integer("limit")
				}
			}
		}
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	t, err := s.svc.Timeline(r.Context(), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, t)
}

// ---- review ----

func (s *Server) review(w http.ResponseWriter, r *http.Request) {
	q := query{r}
	limit, err := q.integer("limit")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	inbox, err := s.svc.ReviewInbox(r.Context(), service.InboxInput{
		Project: q.str("project"), Kinds: q.list("kinds"), SourceType: q.str("source_type"),
		Sort: q.str("sort"), Limit: limit, Cursor: q.str("cursor"), Verdict: q.str("verdict"),
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, inbox)
}

type approveBody struct {
	Patch  json.RawMessage `json:"patch"`
	Reason string          `json:"reason"`
}

type rejectBody struct {
	Reason string `json:"reason"`
}

type mergeBody struct {
	IntoID string          `json:"into_id"`
	Patch  json.RawMessage `json:"patch"`
	Reason string          `json:"reason"`
}

func optionalPatch(raw json.RawMessage) (*service.Patch, error) {
	if len(bytes.TrimSpace(raw)) == 0 || string(bytes.TrimSpace(raw)) == "null" {
		return nil, nil
	}
	p, err := service.DecodePatch(raw)
	if err != nil {
		return nil, err
	}
	return &p, nil
}

func (s *Server) reviewAction(w http.ResponseWriter, r *http.Request) {
	rawID, verb := splitAction(r.PathValue("id"))
	id, err := pathID(r, rawID)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	ctx := r.Context()
	switch verb {
	case "approve":
		var b approveBody
		if err := decode(r, &b); err != nil {
			s.fail(w, r, err)
			return
		}
		p, err := optionalPatch(b.Patch)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		n, err := s.svc.ApproveWithReason(ctx, id, p, b.Reason, service.ActorUser)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, service.ReviewOutcome{ID: n.ID, Status: n.Status, Version: n.Version, DraftID: id})
	case "reject":
		var b rejectBody
		if err := decode(r, &b); err != nil {
			s.fail(w, r, err)
			return
		}
		if err := s.svc.Reject(ctx, id, b.Reason, service.ActorUser); err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"id": id, "status": "rejected"})
	case "merge":
		var b mergeBody
		if err := decode(r, &b); err != nil {
			s.fail(w, r, err)
			return
		}
		into, err := uuid.Parse(strings.TrimSpace(b.IntoID))
		if err != nil {
			s.fail(w, r, badInput("into_id", "into_id %q is not a UUID", b.IntoID))
			return
		}
		p, err := optionalPatch(b.Patch)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		n, err := s.svc.MergeDraft(ctx, id, into, p, b.Reason, service.ActorUser)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		writeJSON(w, http.StatusOK, service.ReviewOutcome{ID: n.ID, Status: n.Status, Version: n.Version, DraftID: id})
	default:
		writeError(w, http.StatusNotFound, apiError{Code: "not_found", Message: fmt.Sprintf("unknown review action %q; use :approve, :reject or :merge", verb)})
	}
}

// ---- reviewer suggestions (ADR-0009) ----

type reasonBody struct {
	Reason string `json:"reason"`
}

// applySuggestion applies the reviewer's verdict on behalf of the user who
// clicked it; approve is allowed here because a human chose it.
func (s *Server) applySuggestion(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := decode(r, &struct{}{}); err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.svc.ApplySuggestion(r.Context(), id, service.ApplyOptions{By: service.ActorUser, AllowApprove: true})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) dismissSuggestion(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	if err := decode(r, &struct{}{}); err != nil {
		s.fail(w, r, err)
		return
	}
	if err := s.svc.DismissSuggestion(r.Context(), id); err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, map[string]any{"draft_id": id, "dismissed": true})
}

// reopenDraft undoes a reject, a merge or an automatic rescope.
func (s *Server) reopenDraft(w http.ResponseWriter, r *http.Request) {
	id, err := pathID(r, r.PathValue("id"))
	if err != nil {
		s.fail(w, r, err)
		return
	}
	var b reasonBody
	if err := decode(r, &b); err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.svc.Reopen(r.Context(), id, b.Reason, service.ActorUser)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) autoReviewHistory(w http.ResponseWriter, r *http.Request) {
	limit, err := query{r}.integer("limit")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.svc.AutoReviewHistory(r.Context(), limit)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

type bulkBody struct {
	IDs    []string `json:"ids"`
	Reason string   `json:"reason"`
}

type bulkItem struct {
	DraftID uuid.UUID  `json:"draft_id"`
	OK      bool       `json:"ok"`
	ID      *uuid.UUID `json:"id,omitempty"`
	Status  string     `json:"status,omitempty"`
	Version int        `json:"version,omitempty"`
	Error   *apiError  `json:"error,omitempty"`
}

func (s *Server) bulk(approve bool) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		var b bulkBody
		if err := decode(r, &b); err != nil {
			s.fail(w, r, err)
			return
		}
		ids := make([]uuid.UUID, 0, len(b.IDs))
		for i, raw := range b.IDs {
			id, err := uuid.Parse(strings.TrimSpace(raw))
			if err != nil {
				s.fail(w, r, badInput(fmt.Sprintf("ids[%d]", i), "%q is not a UUID", raw))
				return
			}
			ids = append(ids, id)
		}
		res, err := s.svc.BulkReview(r.Context(), ids, approve, b.Reason, service.ActorUser)
		if err != nil {
			s.fail(w, r, err)
			return
		}
		out := struct {
			Results  []bulkItem `json:"results"`
			Approved int        `json:"approved,omitempty"`
			Rejected int        `json:"rejected,omitempty"`
			Failed   int        `json:"failed"`
		}{Results: []bulkItem{}}
		for _, it := range res {
			bi := bulkItem{DraftID: it.DraftID, OK: it.OK, ID: it.ID, Status: string(it.Status), Version: it.Version}
			if it.Error != nil {
				_, e := errorFor(it.Error)
				bi.Error = &e
				out.Failed++
			} else if approve {
				out.Approved++
			} else {
				out.Rejected++
			}
			out.Results = append(out.Results, bi)
		}
		writeJSON(w, http.StatusOK, out)
	}
}

// ---- projects, matrix, plans ----

func (s *Server) projects(w http.ResponseWriter, r *http.Request) {
	res, err := s.svc.ProjectList(r.Context())
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) projectsMap(w http.ResponseWriter, r *http.Request) {
	q := query{r}
	in := service.MapInput{Level: q.str("level")}
	var err error
	if in.Since, err = q.time("since"); err == nil {
		in.IncludeInactive, err = q.boolean("include_inactive", false)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.svc.ProjectsMap(r.Context(), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) matrix(w http.ResponseWriter, r *http.Request) {
	q := query{r}
	res, err := s.svc.ConventionMatrix(r.Context(), service.MatrixInput{
		Projects: q.list("projects"), Categories: q.list("categories"), Enforcement: q.str("enforcement"),
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) plans(w http.ResponseWriter, r *http.Request) {
	q := query{r}
	in := service.PlansInput{Project: q.str("project")}
	var err error
	if in.ProjectOnly, err = q.boolean("project_only", false); err == nil {
		in.IncludeInactive, err = q.boolean("include_inactive", false)
	}
	if err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.svc.Plans(r.Context(), in)
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// commitments serves the Promises tab (ADR-0006): the lore_commitments
// filters plus groups and the counterparty list.
func (s *Server) commitments(w http.ResponseWriter, r *http.Request) {
	q := query{r}
	limit, err := q.integer("limit")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.svc.CommitmentBoard(r.Context(), service.CommitmentsInput{
		Status: q.str("status"), Direction: q.str("direction"), DueBefore: q.str("due_before"),
		Counterparty: q.str("counterparty"), Project: q.str("project"), Limit: limit,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

func (s *Server) activity(w http.ResponseWriter, r *http.Request) {
	q := query{r}
	days, err := q.integer("days")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	recent, err := q.integer("recent")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	res, err := s.svc.Activity(r.Context(), service.ActivityInput{
		Project: q.str("project"), Path: q.str("path"), Days: days, Author: q.str("author"), Recent: recent,
	})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	writeJSON(w, http.StatusOK, res)
}

// ---- health, meta ----

func (s *Server) healthReport(w http.ResponseWriter, r *http.Request) {
	q := query{r}
	stale, err := q.integer("stale_days")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	limit, err := q.integer("limit")
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rep, err := s.svc.Report(r.Context(), service.HealthInput{StaleDays: stale, Limit: limit})
	if err != nil {
		s.fail(w, r, err)
		return
	}
	rep.Services = s.services(r)
	delete(rep.Services, "status")
	writeJSON(w, http.StatusOK, rep)
}

func (s *Server) meta(w http.ResponseWriter, _ *http.Request) {
	writeJSON(w, http.StatusOK, service.MetaInfo(s.version))
}
