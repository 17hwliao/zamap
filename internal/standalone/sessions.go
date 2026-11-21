package standalone

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"agentmesh/internal/agentsessions"
)

type SessionListInput struct {
	Sources []string
	Query   string
	Limit   int
}

// ListSessions indexes the local agent session stores on demand. Nothing is
// written to the catalog; the result is a read-only view for the workbench.
func (a *App) ListSessions(ctx context.Context, input SessionListInput) (agentsessions.Result, error) {
	if a.sessions == nil {
		return agentsessions.Result{}, agentsessions.ErrNotFound
	}
	return a.sessions.Scan(ctx, agentsessions.Options{
		Sources: input.Sources,
		Query:   input.Query,
		Limit:   input.Limit,
	})
}

func (a *App) GetSession(ctx context.Context, source, id string) (agentsessions.Session, error) {
	if a.sessions == nil {
		return agentsessions.Session{}, agentsessions.ErrNotFound
	}
	return a.sessions.Detail(ctx, source, id)
}

func (s *adminService) handleSessions(w http.ResponseWriter, r *http.Request) {
	s.requireSessionOrWrite(w, r, func(w http.ResponseWriter, r *http.Request, _ adminSession) {
		if r.Method != http.MethodGet && r.Method != http.MethodHead {
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		trimmed := strings.Trim(strings.TrimPrefix(r.URL.Path, "/admin/sessions"), "/")
		if trimmed == "" {
			limit := 0
			if raw := r.URL.Query().Get("limit"); raw != "" {
				parsed, err := strconv.Atoi(raw)
				if err != nil || parsed < 0 {
					writeError(w, http.StatusBadRequest, "invalid_limit")
					return
				}
				limit = parsed
			}
			result, err := s.app.ListSessions(r.Context(), SessionListInput{
				Sources: r.URL.Query()["source"],
				Query:   r.URL.Query().Get("q"),
				Limit:   limit,
			})
			if err != nil {
				writeError(w, http.StatusInternalServerError, "session_scan_failed")
				return
			}
			writeJSON(w, http.StatusOK, result)
			return
		}
		parts := strings.Split(trimmed, "/")
		if len(parts) != 2 {
			writeError(w, http.StatusNotFound, "not_found")
			return
		}
		session, err := s.app.GetSession(r.Context(), parts[0], parts[1])
		if errors.Is(err, agentsessions.ErrNotFound) {
			writeError(w, http.StatusNotFound, "session_not_found")
			return
		}
		if err != nil {
			writeError(w, http.StatusInternalServerError, "session_read_failed")
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"session": session})
	}, false)
}
