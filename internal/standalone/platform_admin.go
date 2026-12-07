package standalone

import (
	"net/http"
	"runtime"
	"strings"

	"agentmesh/internal/platform"
)

func (a *App) keepAwakeController() *platform.KeepAwakeController {
	a.platformMu.Lock()
	defer a.platformMu.Unlock()
	if a.keepAwake == nil {
		a.keepAwake = platform.NewKeepAwakeController()
	}
	return a.keepAwake
}

func (s *adminService) handlePlatformService(w http.ResponseWriter, r *http.Request) {
	mutation := r.Method != http.MethodGet && r.Method != http.MethodHead
	s.requireSessionOrWrite(w, r, func(w http.ResponseWriter, r *http.Request, _ adminSession) {
		switch r.URL.Path {
		case "/admin/platform/status":
			if r.Method != http.MethodGet {
				writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
				return
			}
			asStatus, _ := s.app.autoStart.Status()
			writeJSON(w, http.StatusOK, map[string]any{
				"os":        runtime.GOOS,
				"arch":      runtime.GOARCH,
				"version":   platform.CurrentVersion,
				"autostart": asStatus,
				"keepawake": s.app.keepAwakeController().Status(),
			})
		case "/admin/platform/autostart":
			if r.Method != http.MethodPost {
				writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
				return
			}
			var in struct {
				Enabled bool `json:"enabled"`
			}
			if err := decodeJSON(r, &in); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_json")
				return
			}
			var (
				st  platform.AutoStartStatus
				err error
			)
			if in.Enabled {
				st, err = s.app.autoStart.Enable()
			} else {
				st, err = s.app.autoStart.Disable()
			}
			if err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"autostart": st})
		case "/admin/platform/keepawake":
			if r.Method != http.MethodPost {
				writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
				return
			}
			var in struct {
				Enabled bool `json:"enabled"`
			}
			if err := decodeJSON(r, &in); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_json")
				return
			}
			st, err := s.app.keepAwakeController().SetEnabled(in.Enabled)
			if err != nil {
				writeError(w, http.StatusInternalServerError, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, map[string]any{"keepawake": st})
		case "/admin/platform/check-update":
			if r.Method != http.MethodGet {
				writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
				return
			}
			endpoint := strings.TrimSpace(r.URL.Query().Get("url"))
			res, err := platform.CheckUpdate(r.Context(), platform.CurrentVersion, endpoint, nil)
			if err != nil {
				writeError(w, http.StatusBadGateway, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, res)
		case "/admin/agents/versions":
			if r.Method != http.MethodGet {
				writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
				return
			}
			items := platform.ScanAgentCLIVersions(r.Context(), s.app.versionRunner)
			writeJSON(w, http.StatusOK, map[string]any{"data": items})
		default:
			writeError(w, http.StatusNotFound, "not_found")
		}
	}, mutation)
}
