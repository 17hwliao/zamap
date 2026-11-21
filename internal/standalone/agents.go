package standalone

import (
	"errors"
	"net/http"
	"os"
	"strings"

	"agentmesh/internal/agentconfig"
)

type agentTargetInput struct {
	Model   string `json:"model"`
	BaseURL string `json:"base_url"`
	APIKey  string `json:"api_key"`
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
		models = append(models, snapshot.GroupList...)
	}
	writeJSON(w, http.StatusOK, map[string]any{
		"data":             agentconfig.List(agentconfig.DefaultEnv()),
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
		// Preview is read-only: it lets the operator inspect the exact bytes even
		// before the target model is enabled. Apply still requires a live model.
		change, err := agentconfig.Preview(agentconfig.DefaultEnv(), agentID, targetFrom(input))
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
		result, err := agentconfig.Apply(agentconfig.DefaultEnv(), s.app.cfg.DataDir, agentID, targetFrom(input.agentTargetInput))
		if err != nil {
			s.app.manager.Audit(r.Context(), sessionActor(session), "agent.configure", agentID, "error", err.Error())
			writeAgentError(w, err)
			return
		}
		s.app.manager.Audit(r.Context(), sessionActor(session), "agent.configure", agentID, "ok", result.Path)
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
		result, err := agentconfig.Rollback(agentconfig.DefaultEnv(), s.app.cfg.DataDir, agentID, input.BackupID)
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
		if candidate == model {
			return nil
		}
	}
	return errAgentModelNotAvailable
}

func targetFrom(input agentTargetInput) agentconfig.Target {
	return agentconfig.Target{Model: input.Model, BaseURL: input.BaseURL, APIKey: input.APIKey}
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
