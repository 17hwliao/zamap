package standalone

import "net/http"

func (a *App) registerExtendedDataRoutes(mux *http.ServeMux) {
	mux.Handle("/v1/responses", a.authenticate(a.middlewareGuard(a.privacyGuard(http.HandlerFunc(a.handleResponses)))))
	mux.Handle("/v1/codex/models", a.authenticate(http.HandlerFunc(a.handleCodexModels)))
	mux.Handle("/v1/usage/quota", a.authenticate(http.HandlerFunc(a.handleUsageQuota)))
}
