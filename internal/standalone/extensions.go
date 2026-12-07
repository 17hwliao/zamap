package standalone

import "net/http"

func (a *App) registerExtendedDataRoutes(mux *http.ServeMux) {
	mux.Handle("/mcp", a.authenticate(http.HandlerFunc(a.handleMCP)))
	mux.Handle("/v1/responses", a.authenticate(a.middlewareGuard(a.privacyGuard(http.HandlerFunc(a.handleResponses)))))
	mux.Handle("/v1/codex/models", a.authenticate(http.HandlerFunc(a.handleCodexModels)))
	mux.Handle("/v1/usage/quota", a.authenticate(http.HandlerFunc(a.handleUsageQuota)))
	mux.Handle("/v1beta/models", a.authenticate(http.HandlerFunc(a.handleGeminiModels)))
	mux.Handle("/v1beta/models/", a.authenticate(a.middlewareGuard(a.privacyGuard(http.HandlerFunc(a.handleGemini)))))
}
