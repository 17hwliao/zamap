package standalone

import (
	"errors"
	"net/http"
	"os"
	"strings"

	"agentmesh/internal/agentconfig"
)

type agentTargetInput struct {
	Model           string `json:"model"`
	BaseURL         string `json:"base_url"`
	APIKey          string `json:"api_key"`
	ReasoningEffort string `json:"reasoning_effort,omitempty"`
}

var errAgentModelNotAvailable = errors.New("agent_model_not_available")

func (s *adminService) handleAgents(w http.ResponseWriter, r *http.Request) {
	s.requireSessionOrWrite(w, r, func(w http.ResponseWriter, r *http.Request, session adminSession) {
		switch {
		case r.URL.Path == "/admin/agents" && r.Method == http.MethodGet:
			s.listAgents(w, r)
		case strings.HasPrefix(r.URL.Path, "/admin/agents/"):
			s.mutateAgent(w, r, session)
		default:
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
		}
	}, true)
}

func (s *adminService) listAgents(w http.ResponseWriter, r *http.Request) {
	snapshot := s.app.manager.Snapshot()
	models := []string{}
	if snapshot != nil {
		models = append(models, snapshot.ModelList...)
		for _, g := range snapshot.GroupList {
			models = append(models, "group/"+g)
		}
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data":             agentconfig.List(s.app.agentEnv()),
		"models":           models,
		"default_base_url": s.app.dataURL,
	})
}

func (s *adminService) mutateAgent(w http.ResponseWriter, r *http.Request, session adminSession) {
	rest := strings.TrimPrefix(r.URL.Path, "/admin/agents/")
	parts := strings.Split(rest, "/")
	if len(parts) != 2 || parts[0] == "" {
		writeError(w, http.StatusNotFound, "not_found")
		return
	}
	agentID, action := parts[0], parts[1]
	env := s.app.agentEnv()
	switch action {
	case "preview":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		var input agentTargetInput
		if err := decodeJSON(r, &input); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_json")
			return
		}
		target := s.buildAgentTarget(agentID, input)
		// Preview is read-only: it lets the operator inspect the exact bytes even
		// before the target model is enabled. Apply still requires a live model.
		change, err := agentconfig.Preview(env, agentID, target)
		if err != nil {
			writeAgentError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, change)
	case "apply":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		var input struct {
			agentTargetInput
			Confirm bool `json:"confirm"`
		}
		if err := decodeJSON(r, &input); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_json")
			return
		}
		if !input.Confirm {
			writeError(w, http.StatusUnprocessableEntity, "agent_apply_requires_confirm")
			return
		}
		if err := s.checkAgentModel(input.Model); err != nil {
			writeAgentError(w, err)
			return
		}
		target := s.buildAgentTarget(agentID, input.agentTargetInput)
		result, err := agentconfig.Connect(env, s.app.cfg.DataDir, agentID, target)
		if err != nil {
			s.app.manager.Audit(r.Context(), sessionActor(session), "agent.configure", agentID, "error", err.Error())
			writeAgentError(w, err)
			return
		}
		if agentID == "codex" && s.app.store != nil {
			_ = s.app.store.SetMeta(r.Context(), metaCodexDefaultModel, strings.TrimSpace(input.Model))
		}
		s.app.manager.Audit(r.Context(), sessionActor(session), "agent.configure", agentID, "ok", result.Path)
		writeJSON(w, http.StatusOK, result)
	case "drift":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		status, err := agentconfig.Drift(env, s.app.cfg.DataDir, agentID)
		if err != nil {
			writeAgentError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, status)
	case "disconnect":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		var input struct {
			Confirm bool `json:"confirm"`
		}
		if r.ContentLength != 0 {
			if err := decodeJSON(r, &input); err != nil {
				writeError(w, http.StatusBadRequest, "invalid_json")
				return
			}
		}
		if !input.Confirm {
			writeError(w, http.StatusUnprocessableEntity, "agent_disconnect_requires_confirm")
			return
		}
		result, err := agentconfig.Disconnect(env, s.app.cfg.DataDir, agentID)
		if err != nil {
			s.app.manager.Audit(r.Context(), sessionActor(session), "agent.disconnect", agentID, "error", err.Error())
			writeAgentError(w, err)
			return
		}
		s.app.manager.Audit(r.Context(), sessionActor(session), "agent.disconnect", agentID, "ok", result.Path)
		writeJSON(w, http.StatusOK, result)
	case "backups":
		if r.Method != http.MethodGet {
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		backups, err := agentconfig.Backups(s.app.cfg.DataDir, agentID)
		if err != nil {
			writeAgentError(w, err)
			return
		}
		writeJSON(w, http.StatusOK, map[string]any{"data": backups})
	case "rollback":
		if r.Method != http.MethodPost {
			writeError(w, http.StatusMethodNotAllowed, "method_not_allowed")
			return
		}
		var input struct {
			BackupID string `json:"backup_id"`
			Confirm  bool   `json:"confirm"`
		}
		if err := decodeJSON(r, &input); err != nil {
			writeError(w, http.StatusBadRequest, "invalid_json")
			return
		}
		if !input.Confirm {
			writeError(w, http.StatusUnprocessableEntity, "agent_rollback_requires_confirm")
			return
		}
		result, err := agentconfig.Rollback(env, s.app.cfg.DataDir, agentID, input.BackupID)
		if err != nil {
			s.app.manager.Audit(r.Context(), sessionActor(session), "agent.rollback", agentID, "error", err.Error())
			writeAgentError(w, err)
			return
		}
		s.app.manager.Audit(r.Context(), sessionActor(session), "agent.rollback", agentID, "ok", result.Path)
		writeJSON(w, http.StatusOK, result)
	default:
		writeError(w, http.StatusNotFound, "not_found")
	}
}

func (s *adminService) checkAgentModel(model string) error {
	model = strings.TrimSpace(model)
	if model == "" {
		return errAgentModelNotAvailable
	}
	snapshot := s.app.manager.Snapshot()
	if snapshot == nil {
		return errAgentModelNotAvailable
	}
	for _, candidate := range snapshot.ModelList {
		if candidate == model {
			return nil
		}
	}
	for _, candidate := range snapshot.GroupList {
		if candidate == model || "group/"+candidate == model {
			return nil
		}
	}
	return errAgentModelNotAvailable
}

func (s *adminService) buildAgentTarget(agentID string, input agentTargetInput) agentconfig.Target {
	target := agentconfig.Target{
		Model:           input.Model,
		BaseURL:         input.BaseURL,
		APIKey:          input.APIKey,
		ReasoningEffort: input.ReasoningEffort,
	}
	if agentID == "codex" && s.app != nil && s.app.manager != nil {
		if raw, err := s.app.manager.RenderCodexCatalogJSONForKey(input.ReasoningEffort, input.Model, input.APIKey); err == nil {
			target.CatalogJSON = raw
		}
	}
	return target
}

func sessionActor(session adminSession) string {
	if session.CSRF != "" {
		return "local-admin"
	}
	return "admin"
}

func writeAgentError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, agentconfig.ErrUnsupported):
		writeError(w, http.StatusUnprocessableEntity, "agent_unsupported")
	case errors.Is(err, agentconfig.ErrInvalidInput):
		writeError(w, http.StatusUnprocessableEntity, "agent_invalid_input")
	case errors.Is(err, agentconfig.ErrJSONComments):
		writeError(w, http.StatusUnprocessableEntity, "agent_json_comments_unsupported")
	case errors.Is(err, agentconfig.ErrUnsafePath):
		writeError(w, http.StatusForbidden, "agent_unsafe_path")
	case errors.Is(err, agentconfig.ErrNotConnected):
		writeError(w, http.StatusConflict, "agent_not_connected")
	case errors.Is(err, os.ErrNotExist):
		writeError(w, http.StatusNotFound, "agent_backup_not_found")
	case errors.Is(err, errAgentModelNotAvailable):
		writeError(w, http.StatusUnprocessableEntity, "agent_model_not_available")
	case strings.Contains(err.Error(), "backup"):
		writeError(w, http.StatusUnprocessableEntity, "agent_backup_invalid")
	default:
		writeError(w, http.StatusInternalServerError, "agent_operation_failed")
	}
}
