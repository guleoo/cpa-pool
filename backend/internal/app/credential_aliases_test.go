package app

import "testing"

func TestUsageCredentialAliasRequiresAnUnambiguousCurrentIdentity(t *testing.T) {
	ptr := func(v string) *string { return &v }
	inventory := []credentialItem{{Name: "one.json", AuthIndex: "one", Provider: "codex", Account: "one@example.com", Note: " First "}, {Name: "shared.json", AuthIndex: "two", Provider: "codex", Account: "shared@example.com", Note: "Second"}, {Name: "shared.json", AuthIndex: "three", Provider: "codex", Account: "shared@example.com", Note: ""}}
	for _, tc := range []struct {
		name   string
		record UsageRecord
		want   string
	}{
		{"exact index", UsageRecord{AuthIndex: ptr("one"), Provider: ptr("codex")}, "First"},
		{"index selects shared file", UsageRecord{AuthIndex: ptr("two"), Source: ptr("shared.json"), Provider: ptr("codex")}, "Second"},
		{"exact filename", UsageRecord{Source: ptr("one.json"), Provider: ptr("codex")}, "First"},
		{"historical email", UsageRecord{Source: ptr("one@example.com"), Provider: ptr("codex")}, "First"},
		{"OpenAI telemetry with Codex email", UsageRecord{Source: ptr("one@example.com"), Provider: ptr("openai")}, "First"},
		{"source account", UsageRecord{SourceAccount: ptr("one@example.com"), Provider: ptr("codex")}, "First"},
		{"ambiguous shared file", UsageRecord{Source: ptr("shared.json"), Provider: ptr("codex")}, ""},
		{"ambiguous shared email including empty note", UsageRecord{Source: ptr("shared@example.com"), Provider: ptr("codex")}, ""},
		{"same index conflicting auth file", UsageRecord{AuthIndex: ptr("one"), Auth: ptr("replaced.json"), Provider: ptr("codex")}, ""},
		{"same index conflicting source account file", UsageRecord{AuthIndex: ptr("one"), SourceAccount: ptr("replaced.json"), Provider: ptr("codex")}, ""},
		{"same index conflicting source email", UsageRecord{AuthIndex: ptr("one"), Source: ptr("different@example.com"), Provider: ptr("codex")}, ""},
		{"same index conflicting source account email", UsageRecord{AuthIndex: ptr("one"), SourceAccount: ptr("different@example.com"), Provider: ptr("codex")}, ""},
		{"same index corroborated file and email", UsageRecord{AuthIndex: ptr("one"), Auth: ptr("one.json"), Source: ptr("one@example.com"), Provider: ptr("codex")}, "First"},
		{"camel provider snapshot", UsageRecord{AuthIndex: ptr("one"), Provider: ptr("claude"), RawJSON: `{"authProviderSnapshot":"codex"}`}, "First"},
		{"provider conflict", UsageRecord{AuthIndex: ptr("one"), Provider: ptr("claude")}, ""},
		{"authoritative provider snapshot", UsageRecord{AuthIndex: ptr("one"), Provider: ptr("openai"), RawJSON: `{"auth_provider_snapshot":"codex"}`}, "First"},
		{"camel raw index", UsageRecord{RawJSON: `{"authIndex":"one"}`, Provider: ptr("codex")}, "First"},
		{"removed index never relinks by email", UsageRecord{AuthIndex: ptr("removed"), Source: ptr("one@example.com"), Provider: ptr("codex")}, ""},
		{"unknown", UsageRecord{Source: ptr("unknown@example.com")}, ""},
		{"no substring matching", UsageRecord{Source: ptr("prefix-one.json")}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := usageCredentialAlias(tc.record, newCredentialUsageMatcher(inventory)); got != tc.want {
				t.Fatalf("alias=%q want%q", got, tc.want)
			}
		})
	}
	duplicate := append(append([]credentialItem{}, inventory...), credentialItem{Name: "duplicate.json", AuthIndex: "one", Provider: "codex", Note: "Other"})
	if got := usageCredentialAlias(UsageRecord{AuthIndex: ptr("one"), Provider: ptr("codex")}, newCredentialUsageMatcher(duplicate)); got != "" {
		t.Fatalf("ambiguous index=%q", got)
	}
	inventory[0].Note = ""
	if got := usageCredentialAlias(UsageRecord{AuthIndex: ptr("one"), Provider: ptr("codex")}, newCredentialUsageMatcher(inventory)); got != "" {
		t.Fatalf("cleared note=%q", got)
	}
}
