package standalone

import (
	"net/http"
	"runtime"
	"strings"

	"agentmesh/internal/platform"
)

func (a *App) currentVersion() string {
	if v := strings.TrimSpace(a.cfg.Version); v != "" {
		return v
	}
	return platform.CurrentVersion
}

func (a *App) keepAwakeController() *platform.KeepAwakeController {
	a.platformMu.Lock()
	defer a.platformMu.Unlock()
	if a.keepAwake == nil {
		a.keepAwake = platform.NewKeepAwakeController()
	}
	return a.keepAwake
}

func (a *App) updateWatcherController() *platform.UpdateWatcher {
	a.platformMu.Lock()
	defer a.platformMu.Unlock()
	if a.updateWatcher == nil {
		a.updateWatcher = platform.NewUpdateWatcher(platform.UpdateWatcherConfig{
			CurrentVersion:         a.currentVersion(),
			Endpoint:               a.cfg.UpdateEndpoint,
			Interval:               a.cfg.UpdateCheckInterval,
			DisableAutoUpdateCheck: a.cfg.DisableAutoUpdateCheck,
		})
	}
	return a.updateWatcher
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
				"os":            runtime.GOOS,
				"arch":          runtime.GOARCH,
				"version":       s.app.currentVersion(),
				"autostart":     asStatus,
				"keepawake":     s.app.keepAwakeController().Status(),
				"update_status": s.app.updateWatcherController().Status(),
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
			if endpoint == "" {
				endpoint = strings.TrimSpace(s.app.cfg.UpdateEndpoint)
			}
			res, err := platform.CheckUpdate(r.Context(), s.app.currentVersion(), endpoint, nil)
			s.app.updateWatcherController().RecordResult(res, err)
			if err != nil {
				writeError(w, http.StatusBadGateway, err.Error())
				return
			}
			writeJSON(w, http.StatusOK, res)
		case "/admin/platform/apply-update":
			if r.Method != http.MethodPost {
				writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
				return
			}
			var in struct {
				Confirm  bool   `json:"confirm"`
				Endpoint string `json:"endpoint"`
				Force    bool   `json:"force"`
			}
			if err := decodeJSON(r, &in); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_json")
				return
			}
			if !in.Confirm {
				writeError(w, http.StatusBadRequest, "update_confirm_required")
				return
			}
			endpoint := strings.TrimSpace(in.Endpoint)
			if endpoint == "" {
				endpoint = strings.TrimSpace(s.app.cfg.UpdateEndpoint)
			}
			res, err := platform.ApplyUpdate(r.Context(), platform.ApplyUpdateOptions{
				CurrentVersion: s.app.currentVersion(),
				Endpoint:       endpoint,
				TargetPath:     s.app.cfg.UpdateTargetPath,
				Force:          in.Force,
			})
			if err != nil {
				status := http.StatusBadGateway
				msg := err.Error()
				if strings.Contains(msg, "invalid") || strings.Contains(msg, "insecure") || strings.Contains(msg, "sha256") || strings.Contains(msg, "checksum") || strings.Contains(msg, "too_large") {
					status = http.StatusBadRequest
				}
				writeError(w, status, msg)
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
