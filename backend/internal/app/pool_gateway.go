package app

import (
	"encoding/json"
	"strconv"
	"strings"

	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/pool"
)

func parseRawAuthFilesPayload(body []byte) ([]pool.RawAuthFile, error) {
	var payload any
	if json.Unmarshal(body, &payload) != nil {
		return nil, core.ValidationError("凭证列表返回无效 JSON")
	}
	objects := extractObjectList(payload, []string{"files", "items", "data"})
	out := make([]pool.RawAuthFile, 0, len(objects))
	for _, m := range objects {
		target := credentialIdentity(m)
		if target.Name == "" {
			continue
		}
		prov := strings.ToLower(credentialFirst(m, "provider", "type"))
		priority, _ := strconv.Atoi(credentialText(m["priority"]))
		out = append(out, pool.RawAuthFile{
			ID:                      target.ID,
			Name:                    target.Name,
			AuthIndex:               target.AuthIndex,
			Provider:                prov,
			Account:                 credentialFirst(m, "email", "account", "account_id", "name"),
			Plan:                    credentialSubscriptionPlan(m, prov),
			SubscriptionActiveUntil: credentialTokenSubscriptionUntil(m, prov),
			Note:                    credentialFirst(m, "note"),
			Priority:                priority,
			Disabled:                credentialBool(m["disabled"]),
			RuntimeOnly:             credentialBool(m["runtime_only"]),
			Status:                  credentialFirst(m, "status"),
			StatusMessage:           credentialFirst(m, "status_message"),
			Raw:                     m,
		})
	}
	return out, nil
}

func (a *App) gateway() pool.CPAGateway {
	return a.runtime().Gateway()
}

func (a *App) adapters() *pool.AdapterRegistry {
	return a.runtime().Adapters()
}

// SetPoolGateway allows tests (or custom wiring) to inject a FakeCPAGateway without touching HTTP.
func (a *App) SetPoolGateway(gw pool.CPAGateway) {
	a.runtime().SetPoolGateway(gw)
}

func (a *App) normalizeCredentialItemToPool(item credentialItem) pool.PoolResource {
	raw := pool.RawAuthFile{
		ID:                      item.ID,
		Name:                    item.Name,
		AuthIndex:               item.AuthIndex,
		Provider:                item.Provider,
		Account:                 item.Account,
		Plan:                    item.Plan,
		SubscriptionActiveUntil: item.SubscriptionActiveUntil,
		Note:                    item.Note,
		Priority:                item.Priority,
		Disabled:                item.Disabled,
		RuntimeOnly:             item.RuntimeOnly,
		Status:                  item.Status,
		StatusMessage:           item.StatusMessage,
		Raw:                     item.raw,
	}
	return a.adapters().NormalizeCredential(raw)
}

func rawAuthFileToCredentialItem(raw pool.RawAuthFile) credentialItem {
	return credentialItem{
		ID:                      raw.ID,
		Name:                    raw.Name,
		AuthIndex:               raw.AuthIndex,
		Provider:                raw.Provider,
		Account:                 raw.Account,
		Plan:                    raw.Plan,
		SubscriptionActiveUntil: raw.SubscriptionActiveUntil,
		Note:                    raw.Note,
		Priority:                raw.Priority,
		Disabled:                raw.Disabled,
		RuntimeOnly:             raw.RuntimeOnly,
		Status:                  raw.Status,
		StatusMessage:           raw.StatusMessage,
		Created:                 credentialFirst(raw.Raw, "created_at", "created"),
		Stats:                   credentialStats{Recent: []bool{}},
		raw:                     raw.Raw,
	}
}

func formatProxyHTTPError(prefix string, statusCode int) error {
	return core.FormatProxyHTTPError(prefix, statusCode)
}
