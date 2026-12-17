package api

import (
	"cmp"
	"context"
	"errors"
	"fmt"
	"net/http"
	"path/filepath"
	"strconv"

	"github.com/radutopala/loop/internal/dbview"
)

// registerDatabaseRoutes registers the Database panel's routes. They're the
// owner's alone: an agent reads its databases with its own tools.
func (s *Server) registerDatabaseRoutes(mux *http.ServeMux) {
	mux.HandleFunc("GET /api/channels/{id}/db/schema", s.handleDBSchema)
	mux.HandleFunc("GET /api/channels/{id}/db/rows", s.handleDBRows)
	mux.HandleFunc("POST /api/channels/{id}/db/query", s.handleDBQuery)
	mux.HandleFunc("POST /api/channels/{id}/db/export", s.handleDBExport)
}

// withDatabase opens the database file named by the ?root and ?path
// parameters, which must lie in one of the channel's folders, and runs run
// on it within dbview.QueryTimeout. A failure, run's included, is written
// as the response.
func (s *Server) withDatabase(w http.ResponseWriter, r *http.Request, run func(ctx context.Context, db dbview.Conn) error) {
	if !requireConfigured(w, s.store, "channel listing not configured") {
		return
	}
	dir, err := s.resolveRootDir(r.Context(), r.PathValue("id"), r)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	rel := r.URL.Query().Get("path")
	// The file must lie in the folder: no absolute path and no "..", before
	// validateFilePath also follows symlinks to check where it really is.
	if !filepath.IsLocal(rel) {
		http.Error(w, "the path must lie in the channel's folder", http.StatusBadRequest)
		return
	}
	path, err := s.validateFilePath(dir, rel)
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	timeout := cmp.Or(s.dbTimeoutOverride, dbview.QueryTimeout)
	ctx, cancel := context.WithTimeout(r.Context(), timeout)
	defer cancel()
	db, err := s.databases.Open(ctx, dbview.Target{Path: path})
	if err == nil {
		err = run(ctx, db)
		_ = db.Close()
	}
	if err == nil {
		return
	}
	switch {
	case errors.Is(err, dbview.ErrNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case errors.Is(err, dbview.ErrNotDatabase):
		http.Error(w, err.Error(), http.StatusUnprocessableEntity)
	case errors.Is(ctx.Err(), context.DeadlineExceeded):
		http.Error(w, fmt.Sprintf("stopped after %s", timeout), http.StatusBadRequest)
	default:
		http.Error(w, err.Error(), http.StatusBadRequest)
	}
}

// handleDBSchema handles GET /api/channels/{id}/db/schema?root&path: the
// database's tables, views, indexes and triggers.
func (s *Server) handleDBSchema(w http.ResponseWriter, r *http.Request) {
	s.withDatabase(w, r, func(ctx context.Context, db dbview.Conn) error {
		schema, err := db.Schema(ctx)
		if err != nil {
			return err
		}
		writeJSON(w, schema)
		return nil
	})
}

// handleDBRows handles GET /api/channels/{id}/db/rows: a page of a table's
// rows, filtered by ?where, sorted by ?order (and ?dir=desc), from ?offset.
func (s *Server) handleDBRows(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	limit, ok := parseQueryInt(w, r, "limit", dbview.PageSize, dbview.PageSize)
	if !ok {
		return
	}
	offset := 0
	if v := q.Get("offset"); v != "" {
		n, err := strconv.Atoi(v)
		if err != nil || n < 0 {
			http.Error(w, "invalid offset", http.StatusBadRequest)
			return
		}
		offset = n
	}
	tq := dbview.TableQuery{
		Table:  q.Get("table"),
		Where:  q.Get("where"),
		Order:  q.Get("order"),
		Desc:   q.Get("dir") == "desc",
		Offset: offset,
		Limit:  limit,
	}
	s.withDatabase(w, r, func(ctx context.Context, db dbview.Conn) error {
		page, err := db.Rows(ctx, tq)
		if err != nil {
			return err
		}
		writeJSON(w, page)
		return nil
	})
}

type dbQueryRequest struct {
	SQL   string `json:"sql"`
	Limit int    `json:"limit"`
}

// handleDBQuery handles POST /api/channels/{id}/db/query: one statement
// from the console, which may only read.
func (s *Server) handleDBQuery(w http.ResponseWriter, r *http.Request) {
	var req dbQueryRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	s.withDatabase(w, r, func(ctx context.Context, db dbview.Conn) error {
		res, err := db.Query(ctx, req.SQL, req.Limit)
		if err != nil {
			return err
		}
		writeJSON(w, res)
		return nil
	})
}

type dbExportRequest struct {
	SQL   string `json:"sql"`
	Table string `json:"table"`
	Where string `json:"where"`
	Order string `json:"order"`
	Desc  bool   `json:"desc"`
}

// csvResponse starts a CSV response at its first write, so a failure
// before any row can still answer with an error status.
type csvResponse struct {
	http.ResponseWriter
	started bool
}

func (c *csvResponse) Write(p []byte) (int, error) {
	if !c.started {
		c.started = true
		c.Header().Set("Content-Type", "text/csv; charset=utf-8")
	}
	return c.ResponseWriter.Write(p)
}

// handleDBExport handles POST /api/channels/{id}/db/export: every row of a
// table, or of a statement's result, as CSV.
func (s *Server) handleDBExport(w http.ResponseWriter, r *http.Request) {
	var req dbExportRequest
	if !decodeJSON(w, r, &req) {
		return
	}
	q := dbview.ExportQuery{SQL: req.SQL, Table: req.Table, Where: req.Where, Order: req.Order, Desc: req.Desc}
	s.withDatabase(w, r, func(ctx context.Context, db dbview.Conn) error {
		out := &csvResponse{ResponseWriter: w}
		err := db.Export(ctx, q, out)
		if err != nil && out.started {
			// Rows went out already: the download ends short.
			s.logger.WarnContext(ctx, "database export cut short", "error", err)
			return nil
		}
		return err
	})
}
