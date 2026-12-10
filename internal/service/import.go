package service

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"path/filepath"
	"unicode/utf8"

	"github.com/google/uuid"

	"github.com/VadimKalaskin/lore/internal/domain"
	"github.com/VadimKalaskin/lore/internal/redact"
	"github.com/VadimKalaskin/lore/internal/store"
)

const docsActor = "ingest:docs"

// maxSourceBytes caps imported documents; agent instruction files are small.
const maxSourceBytes = 256 << 10

// ImportResult describes what happened to one document.
type ImportResult struct {
	Path       string    `json:"path"`
	Action     string    `json:"action"` // created, updated, unchanged, skipped
	Reason     string    `json:"reason,omitempty"`
	Redactions int       `json:"redactions,omitempty"`
	SourceID   uuid.UUID `json:"source_id,omitzero"`
	Hash       string    `json:"content_hash,omitempty"`
}

// DocInput is one document to store as a `source` node.
type DocInput struct {
	Path    string // absolute path; uri = file://<path>
	Content []byte
	// Project is a slug or path that decides the scope; empty = resolve Path.
	Project string
	Actor   string // default ingest:docs
}

// ImportSource stores a document as an active `source` node, scoped
// by its own path. See ImportDocument.
func (s *Service) ImportSource(ctx context.Context, path string, content []byte, red *redact.Redactor) (ImportResult, error) {
	return s.ImportDocument(ctx, DocInput{Path: path, Content: content}, red)
}

// ImportDocument stores a document as an active `source` node. Idempotent:
// the same content hash is a no-op, a new hash becomes a new version of the
// same node. Content is redacted before it is stored; the hash is computed
// on the original bytes. Extraction of drafts is queued separately.
func (s *Service) ImportDocument(ctx context.Context, in DocInput, red *redact.Redactor) (ImportResult, error) {
	path, content := in.Path, in.Content
	res := ImportResult{Path: path}
	if len(content) > maxSourceBytes {
		res.Action, res.Reason = "skipped", "file too large"
		return res, nil
	}
	if !utf8.Valid(content) {
		res.Action, res.Reason = "skipped", "not UTF-8 text"
		return res, nil
	}
	sum := sha256.Sum256(content)
	hash := hex.EncodeToString(sum[:])
	res.Hash = hash
	uri := "file://" + path
	body, n := red.Text(string(content))
	res.Redactions = n
	actor := in.Actor
	if actor == "" {
		actor = docsActor
	}

	ref := in.Project
	if ref == "" {
		ref = path
	}
	sc, err := s.ResolveScope(ctx, ref)
	if err != nil {
		return res, err
	}
	title := filepath.Base(path)
	if slug := sc.Slug(); slug != "" {
		where := slug
		if dir := filepath.Dir(sc.RelPath); sc.RelPath != "" && dir != "." {
			where += "/" + filepath.ToSlash(dir)
		}
		title += " · " + where
	}
	attrs, err := json.Marshal(domain.SourceAttrs{URI: uri, ContentHash: hash, SourceType: "file"})
	if err != nil {
		return res, fmt.Errorf("encode source attrs: %w", err)
	}

	cur, err := s.st.SourceByURI(ctx, uri)
	switch {
	case errors.Is(err, store.ErrNotFound):
		n, err := s.st.CreateNode(ctx, store.NewNode{
			Kind: domain.KindSource, Title: title, Body: body, ProjectID: sc.ProjectID(), ComponentID: sc.ComponentID(),
			Attrs: attrs, CreatedBy: actor, Reason: "import " + uri,
		})
		if err != nil {
			return res, err
		}
		res.Action, res.SourceID = "created", n.ID
		return res, nil
	case err != nil:
		return res, err
	}
	res.SourceID = cur.ID
	var curAttrs domain.SourceAttrs
	_ = json.Unmarshal(cur.Attrs, &curAttrs)
	if curAttrs.ContentHash == hash {
		res.Action = "unchanged"
		return res, nil
	}
	_, err = s.st.UpdateNode(ctx, cur.ID, func(n domain.Node) (domain.Node, error) {
		n.Title, n.Body, n.Attrs = title, body, attrs
		if n.Status != domain.StatusActive {
			n.Status = domain.StatusActive
		}
		return n, nil
	}, "content changed", actor)
	if err != nil {
		return res, err
	}
	res.Action = "updated"
	return res, nil
}
