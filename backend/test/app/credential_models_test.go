package apptest

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"sync"
	"testing"
)

func TestCredentialModelsCompositeIdentityAndMetadata(t *testing.T) {
	t.Parallel()
	var mu sync.Mutex
	reads := map[string]int{}
	files := []map[string]any{{"name": "credential.json", "auth_index": "auth-a", "email": "a@example.com", "provider": "codex"}}
	_, handler, cookies := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet {
			t.Errorf("unexpected model write %s", r.Method)
			w.WriteHeader(500)
			return
		}
		w.Header().Set("X-Cpa-Version", "v8.0.33")
		switch r.URL.Path {
		case "/v0/management/auth-files":
			json.NewEncoder(w).Encode(map[string]any{"files": files})
		case "/v0/management/auth-files/models":
			if r.URL.Query().Get("name") != "credential.json" {
				t.Error("wrong file selector")
			}
			mu.Lock()
			reads[r.URL.Path]++
			mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"models": []any{map[string]any{"id": "gpt-main", "display_name": "Main", "type": "chat", "owned_by": "openai", "access_token": "must-not-leak"}}})
		case "/v0/management/model-definitions/codex":
			mu.Lock()
			reads[r.URL.Path]++
			mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"models": []any{map[string]any{"id": "gpt-main"}, map[string]any{"id": "gpt-hidden"}}})
		case "/v0/management/oauth-excluded-models":
			mu.Lock()
			reads[r.URL.Path]++
			mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"oauth-excluded-models": map[string]any{"codex": []string{"gpt-hidden"}}})
		case "/v0/management/oauth-model-alias":
			mu.Lock()
			reads[r.URL.Path]++
			mu.Unlock()
			json.NewEncoder(w).Encode(map[string]any{"oauth-model-alias": map[string]any{"codex": []any{map[string]any{"name": "gpt-main", "alias": "public-main", "fork": true, "secret": "must-not-leak"}}}})
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(404)
		}
	})
	var list struct {
		Items []credentialItem `json:"items"`
	}
	requestJSONForPricingTest(t, handler, http.MethodGet, "/api/credentials", nil, cookies, &list)
	if len(list.Items) != 1 {
		t.Fatal("missing credential")
	}
	target := list.Items[0].Target()
	payload := map[string]any{"targets": []CredentialTarget{target}, "action": "models"}
	unauth := credentialRecorder(handler, "/api/credentials/action", payload, nil)
	if unauth.Code != http.StatusUnauthorized {
		t.Fatalf("unauth status %d", unauth.Code)
	}
	mu.Lock()
	before := len(reads)
	mu.Unlock()
	if before != 0 {
		t.Fatal("unauthorized request reached CPA")
	}
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/users", map[string]any{"username": "model-member", "password": "member-password", "nickname": "Member", "is_admin": false}, cookies, nil)
	member := requestJSONForPricingTest(t, handler, http.MethodPost, "/api/auth/login", map[string]any{"username": "model-member", "password": "member-password"}, nil, nil)
	forbidden := credentialRecorder(handler, "/api/credentials/action", payload, member)
	if forbidden.Code != http.StatusForbidden {
		t.Fatalf("member accessed credential models: %d", forbidden.Code)
	}
	var response struct {
		Items []struct {
			Value credentialModelsPayload `json:"value"`
			Error string                  `json:"error"`
		} `json:"items"`
	}
	requestJSONForPricingTest(t, handler, http.MethodPost, "/api/credentials/action", payload, cookies, &response)
	if len(response.Items) != 1 || response.Items[0].Error != "" {
		t.Fatalf("models action failed %+v", response)
	}
	got := response.Items[0].Value
	if got.RuntimeState != "ready" || got.DefinitionsState != "ready" || got.GlobalRulesState != "ready" || got.AliasesState != "ready" {
		t.Fatalf("wrong source states %+v", got)
	}
	if len(got.Models) != 1 || got.Models[0].DisplayName != "Main" || got.Models[0].Type != "chat" || got.Models[0].OwnedBy != "openai" {
		t.Fatal("model metadata lost", got.Models)
	}
	if len(got.Definitions) != 2 || len(got.GlobalExcluded["codex"]) != 1 || len(got.Aliases["codex"]) != 1 || !got.Aliases["codex"][0].Fork || got.ServerVersion == nil || *got.ServerVersion != "v8.0.33" {
		t.Fatal("missing rules/alias/version")
	}
	encoded, _ := json.Marshal(got)
	if strings.Contains(string(encoded), "must-not-leak") {
		t.Fatal("unapproved upstream fields exposed")
	}
	mu.Lock()
	before = len(reads)
	mu.Unlock()
	if before != 4 {
		t.Fatalf("expected four read sources, got %d", before)
	}
	files[0]["email"] = "changed@example.com"
	stale := credentialRecorder(handler, "/api/credentials/action", payload, cookies)
	if stale.Code != http.StatusUnprocessableEntity {
		t.Fatalf("stale identity allowed %d", stale.Code)
	}
	mu.Lock()
	after := 0
	for _, count := range reads {
		after += count
	}
	mu.Unlock()
	if after != 4 {
		t.Fatal("stale identity fetched data")
	}
}
func TestCredentialModelsPartialFailuresAreSafe(t *testing.T) {
	t.Parallel()
	a, _, _ := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v0/management/auth-files/models":
			w.WriteHeader(404)
			w.Write([]byte(`{"token":"secret-upstream"}`))
		case "/v0/management/model-definitions/gemini":
			w.Write([]byte(`{"models":[{"id":"gemini","display_name":"Gemini"}]}`))
		case "/v0/management/oauth-excluded-models":
			w.WriteHeader(403)
			w.Write([]byte(`secret-upstream`))
		case "/v0/management/oauth-model-alias":
			w.Write([]byte(`{"not-models":"secret-upstream"}`))
		default:
			json.NewEncoder(w).Encode(map[string]any{"files": []any{}})
		}
	})
	value, err := a.credentialModels(context.Background(), credentialItem{Name: "test.json", Provider: "gemini-cli"})
	if err != nil {
		t.Fatal(err)
	}
	got := value.(credentialModelsPayload)
	if got.RuntimeState != "unsupported" || got.DefinitionsState != "ready" || got.GlobalRulesState != "error" || got.AliasesState != "error" {
		t.Fatalf("wrong partial states %+v", got)
	}
	if len(got.Models) != 0 || len(got.Definitions) != 1 || len(got.GlobalExcluded) != 0 || len(got.Aliases) != 0 {
		t.Fatal("unsafe fallback data")
	}
	encoded, _ := json.Marshal(got)
	if strings.Contains(string(encoded), "secret-upstream") {
		t.Fatal("upstream error leaked")
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := a.credentialModels(ctx, credentialItem{Name: "test.json", Provider: "codex"}); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancellation lost: %v", err)
	}
}

func TestCredentialModelsOfficialEmptyConfiguration(t *testing.T) {
	t.Parallel()
	for _, wrapped := range []bool{false, true} {
		t.Run(fmt.Sprint(wrapped), func(t *testing.T) {
			a, _, _ := credentialTestApp(t, func(w http.ResponseWriter, r *http.Request) {
				w.Header().Set("X-Cpa-Version", "8.0.42")
				switch r.URL.Path {
				case "/v0/management/auth-files/models", "/v0/management/model-definitions/codex":
					w.Write([]byte(`{"models":null}`))
				case "/v0/management/oauth-excluded-models":
					if wrapped {
						w.Write([]byte(`{"oauth-excluded-models":null}`))
					} else {
						w.Write([]byte(`null`))
					}
				case "/v0/management/oauth-model-alias":
					if wrapped {
						w.Write([]byte(`{"oauth-model-alias":null}`))
					} else {
						w.Write([]byte(`null`))
					}
				default:
					w.Write([]byte(`{"files":[]}`))
				}
			})
			value, err := a.credentialModels(context.Background(), credentialItem{Name: "empty.json", Provider: "codex"})
			if err != nil {
				t.Fatal(err)
			}
			got := value.(credentialModelsPayload)
			if got.RuntimeState != "ready" || got.DefinitionsState != "ready" || got.GlobalRulesState != "ready" || got.AliasesState != "ready" || len(got.GlobalExcluded) != 0 || len(got.Aliases) != 0 {
				t.Fatalf("official empty configuration rejected: %+v", got)
			}
		})
	}
}
