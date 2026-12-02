package apptest

import (
	"context"
	"encoding/json"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func TestModelRequestRejectsRedirectWithoutFollowingOrChangingMethod(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	for _, endpoint := range []string{modelRequestEndpointChatCompletions, modelRequestEndpointResponses, modelRequestEndpointClaudeMessages} {
		for _, code := range []int{301, 302, 303, 307, 308} {
			t.Run(endpoint+"/"+http.StatusText(code), func(t *testing.T) {
				calls, redirected := 0, 0
				server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
					if r.URL.Path == "/redirected" {
						redirected++
						io.WriteString(w, `{}`)
						return
					}
					calls++
					if r.Method != http.MethodPost || r.URL.Path != "/prefix/v1"+modelRequestEndpointPath(endpoint) {
						t.Errorf("unexpected request %s %s", r.Method, r.URL.Path)
					}
					if r.Header.Get("Content-Type") != "application/json" {
						t.Error("missing JSON content type")
					}
					if endpoint == modelRequestEndpointClaudeMessages {
						if r.Header.Get("x-api-key") != "sk-snapshot-one" || r.Header.Get("anthropic-version") != "2023-06-01" {
							t.Error("missing Claude authentication")
						}
					} else if r.Header.Get("Authorization") != "Bearer sk-snapshot-one" {
						t.Error("missing bearer authentication")
					}
					var body map[string]any
					if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body["model"] != "snapshot-model" {
						t.Error("lost generation body", err)
					}
					w.Header().Set("Location", "/redirected")
					w.WriteHeader(code)
				}))
				defer server.Close()
				cfg, err := a.loadConfig(context.Background())
				if err != nil {
					t.Fatal(err)
				}
				cfg.ModelRequestURL = server.URL + "/prefix/v1"
				if err := a.saveConfig(context.Background(), cfg); err != nil {
					t.Fatal(err)
				}
				_, err = a.testCurrentUserModelRequest(context.Background(), &AuthUser{ID: 1, Username: "snapshot-member"}, modelRequestTestPayload{APIKeyHash: hashAPIKey("sk-snapshot-one"), Endpoint: endpoint, Model: "snapshot-model", Message: "ping"})
				if err == nil || !strings.Contains(err.Error(), "重定向") || calls != 1 || redirected != 0 {
					t.Fatalf("calls=%d redirect=%d err=%v", calls, redirected, err)
				}
			})
		}
	}
}

func TestModelRequestResponseRejectsErrorsAndInvalidProtocol(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, endpoint, payload, detail string }{
		{"error in HTTP 200", modelRequestEndpointChatCompletions, `{"error":{"message":"model disabled"}}`, "model disabled"},
		{"failed response", modelRequestEndpointResponses, `{"status":"failed","output":[]}`, "failed"},
		{"cancelled response", modelRequestEndpointResponses, `{"status":"cancelled","output":[]}`, "cancelled"},
		{"incomplete response", modelRequestEndpointResponses, `{"status":"incomplete","incomplete_details":{"reason":"max_output_tokens"},"output":[]}`, "max_output_tokens"},
		{"pending response", modelRequestEndpointResponses, `{"status":"in_progress","output":[]}`, "in_progress"},
		{"Claude error", modelRequestEndpointClaudeMessages, `{"type":"error","error":{"message":"overloaded"}}`, "overloaded"},
		{"null", modelRequestEndpointChatCompletions, `null`, "格式"},
		{"empty object", modelRequestEndpointResponses, `{}`, "格式"},
		{"empty choices", modelRequestEndpointChatCompletions, `{"choices":[]}`, "格式"},
		{"empty message", modelRequestEndpointChatCompletions, `{"choices":[{"message":{}}]}`, "格式"},
		{"wrong Claude protocol", modelRequestEndpointClaudeMessages, `{"choices":[{"message":{"content":"wrong"}}]}`, "格式"},
		{"wrong Responses protocol", modelRequestEndpointResponses, `{"output":{}}`, "格式"},
		{"invalid Claude blocks", modelRequestEndpointClaudeMessages, `{"content":["not a block"]}`, "格式"},
		{"invalid Responses blocks", modelRequestEndpointResponses, `{"output":[{}]}`, "格式"},
		{"malformed JSON", modelRequestEndpointChatCompletions, `not json`, "JSON"},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, _, err := parseModelRequestTestResponse(c.endpoint, []byte(c.payload))
			if err == nil || !strings.Contains(err.Error(), c.detail) {
				t.Fatalf("expected %q error, got %v", c.detail, err)
			}
		})
	}
}

func TestModelRequestResponseAllowsToolsRefusalsAndEmptyText(t *testing.T) {
	t.Parallel()
	cases := []struct{ name, endpoint, payload string }{
		{"chat empty text", modelRequestEndpointChatCompletions, `{"choices":[{"message":{"role":"assistant","content":""}}]}`},
		{"chat tool call", modelRequestEndpointChatCompletions, `{"choices":[{"message":{"tool_calls":[{"type":"function","function":{"name":"lookup","arguments":"{}"}}]}}]}`},
		{"chat refusal", modelRequestEndpointChatCompletions, `{"choices":[{"message":{"refusal":"cannot answer"}}]}`},
		{"responses function call", modelRequestEndpointResponses, `{"status":"completed","output":[{"type":"function_call","name":"lookup","arguments":"{}"}]}`},
		{"responses empty", modelRequestEndpointResponses, `{"status":"completed","output":[]}`},
		{"Claude tool use", modelRequestEndpointClaudeMessages, `{"content":[{"type":"tool_use","name":"lookup","input":{}}]}`},
		{"Claude empty", modelRequestEndpointClaudeMessages, `{"content":[]}`},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			reply, _, err := parseModelRequestTestResponse(c.endpoint, []byte(c.payload))
			if err != nil || reply != "" {
				t.Fatalf("valid non-text response rejected: reply=%q err=%v", reply, err)
			}
		})
	}
}
