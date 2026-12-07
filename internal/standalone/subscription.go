package standalone

import (
	"agentmesh/internal/catalog"
	"agentmesh/internal/identity"
	"agentmesh/internal/subscription"
	"io"
	"net/http"
	"strings"
)

// SubscriptionAccounts exposes explicit adapter registration to local embedders.
// No browser or OS credential discovery is performed by the standalone binary.
func (a *App) SubscriptionAccounts() *subscription.AccountPool { return a.subscriptions }
func (a *App) handleSubscription(w http.ResponseWriter, r *http.Request) {
	if a.subscriptions == nil || !a.subscriptions.Enabled() {
		writeError(w, 404, "subscription_adapters_disabled")
		return
	}
	p, ok := identity.FromContext(r.Context())
	// Display names are user-controlled. Only the catalog's system local key ID
	// may cross this boundary, even if an app key is named "local".
	localID, err := a.store.GetMeta(r.Context(), catalog.MetaLocalKeyID)
	access := subscription.Access{LocalKey: err == nil && localID != "" && ok && p.ID == localID && p.Kind == identity.KindLocal, Loopback: loopbackRequest(r)}
	if !access.LocalKey || !access.Loopback {
		writeError(w, 403, "subscription_local_only")
		return
	}
	if r.Method != http.MethodPost {
		writeError(w, 405, "method_not_allowed")
		return
	}
	b, e := io.ReadAll(http.MaxBytesReader(w, r.Body, 1<<20))
	if e != nil {
		writeError(w, 413, "subscription_body_too_large")
		return
	}
	result, e := a.subscriptions.Call(r.Context(), strings.TrimPrefix(r.URL.Path, "/subscription/"), access, b)
	if e != nil {
		writeError(w, 503, "subscription_account_unavailable")
		return
	}
	w.Header().Set("Content-Type", "application/json")
	_, _ = w.Write(result)
}
