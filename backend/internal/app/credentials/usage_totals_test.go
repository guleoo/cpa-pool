package credentials

import "testing"

func TestCredentialTotalsMatchExactIdentityAndNeverFallbackConflictingIndex(t *testing.T) {
	t.Parallel()
	items := []credentialItem{
		{ID: "one", Name: "one.json", AuthIndex: "one-index", Provider: "codex", Account: "ggbo21feifei@gmail.com"},
		{ID: "two", Name: "two.json", AuthIndex: "two-index", Provider: "claude", Account: "ggbo21feifei@gmail.com"},
	}
	matcher := newCredentialUsageMatcher(items)
	cases := []struct {
		name     string
		identity archivedCredentialIdentity
		want     int
	}{
		{"authorized OpenAI/Codex exact email", archivedCredentialIdentity{provider: "openai", account: "cpa", auth: "cpa", source: "ggbo21feifei@gmail.com"}, 0},
		{"email case", archivedCredentialIdentity{provider: "codex", source: "GGBO21FEIFEI@gmail.com"}, 0},
		{"provider partitions same email", archivedCredentialIdentity{provider: "claude", source: "ggbo21feifei@gmail.com"}, 1},
		{"exact filename", archivedCredentialIdentity{provider: "codex", account: "one.json"}, 0},
		{"index is authoritative", archivedCredentialIdentity{provider: "codex", index: "one-index", source: "ggbo21feifei@gmail.com"}, 0},
		{"unknown index blocks email fallback", archivedCredentialIdentity{provider: "codex", index: "old-index", source: "ggbo21feifei@gmail.com"}, -1},
		{"wrong provider index", archivedCredentialIdentity{provider: "claude", index: "one-index"}, -1},
		{"provider alone is not identity", archivedCredentialIdentity{provider: "codex", source: "codex"}, -1},
		{"filename conflict rejects index reuse", archivedCredentialIdentity{provider: "codex", index: "one-index", account: "replaced.json"}, -1},
		{"email conflict rejects index reuse", archivedCredentialIdentity{provider: "codex", index: "one-index", source: "other@example.com"}, -1},
		{"partial filename is not exact", archivedCredentialIdentity{provider: "codex", account: "prefix-one.json"}, -1},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, _ := matcher.match(tc.identity)
			if got != tc.want {
				t.Fatalf("match=%d want%d", got, tc.want)
			}
		})
	}
	ambiguous := newCredentialUsageMatcher(append(items, credentialItem{ID: "third", Name: "three.json", Provider: "codex", Account: "ggbo21feifei@gmail.com"}))
	if index, uncertain := ambiguous.match(archivedCredentialIdentity{provider: "codex", source: "ggbo21feifei@gmail.com"}); index != -1 || !uncertain {
		t.Fatalf("ambiguous email was assigned index=%d uncertain=%v", index, uncertain)
	}
}
