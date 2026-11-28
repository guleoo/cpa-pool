package credentials

import (
	"cpa-pool/backend/internal/app/core"
	"context"
	"strings"
)

func (s *Service) usageCredentialAliases(ctx context.Context, records []core.UsageRecord, isAdmin bool) map[int]string {
	aliases := make(map[int]string)
	if !isAdmin || len(records) == 0 {
		return aliases
	}
	inventory, err := s.credentialAliasInventory(ctx)
	if err != nil {
		return aliases
	}
	matcher := newCredentialUsageMatcher(inventory)
	for _, record := range records {
		if note := usageCredentialAlias(record, matcher); note != "" {
			aliases[record.ID] = note
		}
	}
	return aliases
}

// Identity collisions remain unresolved even when one candidate has no note.
// An alias belongs to a credential, not to the first matching nonempty label.
func usageCredentialAlias(record core.UsageRecord, matcher *credentialUsageMatcher) string {
	provider := strings.TrimSpace(core.ValueOr(record.Provider, ""))
	if snapshot := core.RawJSONStringField(record.RawJSON, "auth_provider_snapshot"); snapshot != nil {
		provider = strings.TrimSpace(*snapshot)
	}
	if core.RawJSONStringField(record.RawJSON, "auth_provider_snapshot") == nil {
		if snapshot := core.RawJSONStringField(record.RawJSON, "authProviderSnapshot"); snapshot != nil {
			provider = strings.TrimSpace(*snapshot)
		}
	}
	index := strings.TrimSpace(core.ValueOr(record.AuthIndex, ""))
	if index == "" {
		if raw := core.RawJSONStringField(record.RawJSON, "auth_index"); raw != nil {
			index = strings.TrimSpace(*raw)
		}
	}
	if index == "" {
		if raw := core.RawJSONStringField(record.RawJSON, "authIndex"); raw != nil {
			index = strings.TrimSpace(*raw)
		}
	}
	record.Provider = &provider
	record.AuthIndex = &index
	matched, uncertain := matcher.match(observedCredentialIdentity(record))
	if matched < 0 || uncertain {
		return ""
	}
	return strings.TrimSpace(matcher.items[matched].Note)
}
