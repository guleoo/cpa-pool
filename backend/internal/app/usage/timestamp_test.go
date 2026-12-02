package usage

import (
	"context"
	"encoding/json"
	"testing"
	"time"
)

func TestUsageTimestampUsesEventTimeAndPreservesPrecision(t *testing.T) {
	t.Parallel()
	cases := []struct {
		name     string
		payload  string
		expected string
	}{
		{"upstream nano UTC", `{"timestamp":"2026-11-17T16:25:51.932755461Z"}`, "2026-11-18T00:25:51.932755461+08:00"},
		{"same offset", `{"timestamp":"2026-11-18T00:25:51.932+08:00"}`, "2026-11-18T00:25:51.932+08:00"},
		{"number milliseconds", `{"timestamp":1794932751932}`, "2026-11-18T00:25:51.932+08:00"},
		{"string milliseconds", `{"timestamp":"1794932751932"}`, "2026-11-18T00:25:51.932+08:00"},
		{"string seconds", `{"timestamp":"1794932751.932755461"}`, "2026-11-18T00:25:51.932755461+08:00"},
		{"fractional seconds", `{"timestamp":1.5}`, "1970-01-01T08:00:01.5+08:00"},
		{"explicit milliseconds", `{"timestamp_ms":1}`, "1970-01-01T08:00:00.001+08:00"},
		{"alias", `{"requestTime":"1794932751932"}`, "2026-11-18T00:25:51.932+08:00"},
		{"created alias", `{"created":"2026-11-17T16:25:51Z"}`, "2026-11-18T00:25:51+08:00"},
		{"local wallclock", `{"timestamp":"2026-11-18 00:25:51"}`, "2026-11-18T00:25:51+08:00"},
		{"prefer root timestamp", `{"timestamp":"2026-11-17T16:25:51Z","response":{"timestamp":"2000-01-01T00:00:00Z"}}`, "2026-11-18T00:25:51+08:00"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeUsage([]byte(tc.payload))
			if err != nil {
				t.Fatal(err)
			}
			if stamp := got.Timestamp.Format(time.RFC3339Nano); stamp != tc.expected {
				t.Fatalf("timestamp=%s want=%s", stamp, tc.expected)
			}
		})
	}
}
func TestUsageTimestampInvalidProvidedTimeNeverBecomesNow(t *testing.T) {
	t.Parallel()
	for _, input := range []string{`"not-a-date"`, `""`, `true`, `{}`, `"NaN"`, `"Infinity"`, `-1`, `1794932751932000000`} {
		payload := []byte(`{"timestamp":` + input + `}`)
		if _, err := normalizeUsage(payload); err == nil {
			t.Errorf("accepted invalid timestamp %s", input)
		}
	}
	// Missing event time may use receipt time, but unrelated response metadata must
	// not replace it. Existing imports' historical created_at remains untouched.
	before := time.Now()
	got, err := normalizeUsage([]byte(`{"response":{"timestamp":"2000-01-01T00:00:00Z"}}`))
	if err != nil || got.Timestamp.Before(before) || got.Timestamp.After(time.Now()) {
		t.Fatalf("missing event timestamp: %v %v", got.Timestamp, err)
	}
	var input any
	_ = json.Unmarshal([]byte(`{"timestamp_ms":"1794932751932"}`), &input)
	value, ms := usageTimestampValue(input)
	if !ms || value != "1794932751932" {
		t.Fatal("explicit milliseconds field lost its unit")
	}
}

func TestNormalizeUsageRejectsMalformedPendingPayload(t *testing.T) {
	t.Parallel()
	for _, payload := range []string{`{"timestamp":"2026-11-17T16:00:00Z"`, `not-json`, `null`, `[]`, `"text"`} {
		if _, err := normalizeUsage([]byte(payload)); err == nil {
			t.Errorf("accepted malformed event %q", payload)
		}
	}
}

func TestUsageExecutionIdentitySurvivesRedactionAndReplay(t *testing.T) {
	t.Parallel()
	a := newSnapshotTestApp(t)
	first := []byte(`{"execution_id":"execution-unique-1","timestamp":"2026-11-17T16:25:51Z","provider":"openai","model":"snapshot-model","api_key":"sk-snapshot-one","input_tokens":100,"output_tokens":10,"response_headers":{"authorization":"original"}}`)
	replay := []byte(`{"execution_id":"execution-unique-1","timestamp":"2026-11-17T16:25:51Z","provider":"openai","model":"snapshot-model","api_key":"sk-snapshot-one","input_tokens":100,"output_tokens":10,"response_headers":{"authorization":"redacted"}}`)
	original, created, err := a.saveUsageMessage(context.Background(), first)
	if err != nil || !created {
		t.Fatalf("first insert: %v %v", created, err)
	}
	restored, created, err := a.saveUsageMessage(context.Background(), replay)
	if err != nil || created || restored.ID != original.ID {
		t.Fatalf("execution replay duplicated: %v %v", created, err)
	}
	var count int
	if err := a.rt.DB.QueryRow(`SELECT count(*) FROM usage_records`).Scan(&count); err != nil || count != 1 {
		t.Fatalf("records=%d err=%v", count, err)
	}
}
