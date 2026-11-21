package standalone

import (
	"fmt"
	"net/http"
	"strings"

	"agentmesh/internal/catalog"
)

func (s *adminService) handleMiddleware(w http.ResponseWriter, r *http.Request) {
	s.requireSessionOrWrite(w, r, func(w http.ResponseWriter, r *http.Request, session adminSession) {
		if r.URL.Path != "/admin/middleware" || r.Method != http.MethodPut && r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		if r.Method == http.MethodGet {
			writeJSON(w, http.StatusOK, map[string]any{"settings": s.app.manager.MiddlewareSettings()})
			return
		}
		var input catalog.MiddlewareSettings
		if err := decodeJSON(r, &input); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_json")
			return
		}
		settings, err := s.app.manager.SaveMiddlewareSettings(r.Context(), input)
		if err != nil {
			if strings.HasPrefix(err.Error(), "middleware_") {
				writeError(w, http.StatusUnprocessableEntity, stableCode(err))
				return
			}
			writeError(w, http.StatusInternalServerError, "middleware_save_failed")
			return
		}
		s.app.manager.Audit(r.Context(), sessionActor(session), "middleware.update", "settings", "ok",
			fmt.Sprintf("enabled=%t mappings=%s prompt_bytes=%d", settings.Enabled, strings.Join(middlewareMappingPairs(settings), ","), len(settings.SystemPrompt)))
		writeJSON(w, http.StatusOK, map[string]any{"settings": settings})
	}, true)
}
