package credentials

import (
	"context"
	"encoding/json"
	"math"
	"net/http"
	"sync/atomic"
	"testing"
	"time"
)

func TestEvaluateResetCardValueScenarios(t *testing.T) {
	t.Parallel()
	now := time.Date(2026, 12, 1, 12, 0, 0, 0, time.UTC)
	cfg := DefaultAutoResetConfig() // min_value_ratio=0.50, trigger_remaining=5%, expiry_boost=48h

	t.Run("high value when exhausted with 6 days remaining", func(t *testing.T) {
		eval := EvaluateResetCardValue(ResetCardEvalInput{
			HasWeekly:              true,
			WeeklyUsedPercent:      100,
			WeeklyRemainingPercent: 0,
			WeeklyResetAt:          now.Add(6 * 24 * time.Hour),
			WeeklyPeriodSeconds:    defaultWeeklyPeriodSecs,
			AvailableCredits:       2,
			Now:                    now,
			Config:                 cfg,
		})
		if !eval.Eligible || !eval.ShouldReset {
			t.Fatalf("expected ShouldReset=true, got %+v", eval)
		}
		if math.Abs(eval.ValueRatio-(6.0/7.0)) > 0.01 {
			t.Fatalf("value_ratio = %.4f, want ~0.8571", eval.ValueRatio)
		}
	})

	t.Run("low value when exhausted near natural reset", func(t *testing.T) {
		eval := EvaluateResetCardValue(ResetCardEvalInput{
			HasWeekly:              true,
			WeeklyUsedPercent:      100,
			WeeklyRemainingPercent: 0,
			WeeklyResetAt:          now.Add(12 * time.Hour),
			WeeklyPeriodSeconds:    defaultWeeklyPeriodSecs,
			AvailableCredits:       2,
			Now:                    now,
			Config:                 cfg,
		})
		if !eval.Eligible || eval.ShouldReset {
			t.Fatalf("expected ShouldReset=false near natural reset, got %+v", eval)
		}
		if eval.ValueRatio >= cfg.MinValueRatio {
			t.Fatalf("value_ratio = %.4f, want < %.2f", eval.ValueRatio, cfg.MinValueRatio)
		}
	})

	t.Run("expiring before natural reset rescues card when used ratio meets threshold", func(t *testing.T) {
		exp := now.Add(24 * time.Hour) // expires before 3-day weekly reset
		eval := EvaluateResetCardValue(ResetCardEvalInput{
			HasWeekly:              true,
			WeeklyUsedPercent:      75,
			WeeklyRemainingPercent: 25,
			WeeklyResetAt:          now.Add(3 * 24 * time.Hour),
			WeeklyPeriodSeconds:    defaultWeeklyPeriodSecs,
			AvailableCredits:       1,
			EarliestExpiry:         &exp,
			Now:                    now,
			Config:                 cfg,
		})
		if !eval.ExpiresBeforeReset || !eval.ShouldReset {
			t.Fatalf("expected expiring-before-reset card to trigger reset, got %+v", eval)
		}
		if math.Abs(eval.ValueRatio-0.75) > 0.001 {
			t.Fatalf("value_ratio = %.4f, want 0.75", eval.ValueRatio)
		}
	})

	t.Run("does not trigger when remaining above trigger threshold and card not expiring", func(t *testing.T) {
		farExpiry := now.Add(20 * 24 * time.Hour)
		eval := EvaluateResetCardValue(ResetCardEvalInput{
			HasWeekly:              true,
			WeeklyUsedPercent:      80,
			WeeklyRemainingPercent: 20,
			WeeklyResetAt:          now.Add(6 * 24 * time.Hour),
			WeeklyPeriodSeconds:    defaultWeeklyPeriodSecs,
			AvailableCredits:       1,
			EarliestExpiry:         &farExpiry,
			Now:                    now,
			Config:                 cfg,
		})
		if eval.ShouldReset {
			t.Fatalf("expected ShouldReset=false when remaining 20%% > 5%%, got %+v", eval)
		}
	})

	t.Run("near-expiry boost increases value ratio within expiry boost window", func(t *testing.T) {
		// Base = 0.96 * (3/7) = 0.4114 (< 0.50), but card expires in 24h out of 48h window -> boost 1.5x -> 0.617 >= 0.50.
		exp := now.Add(24 * time.Hour)
		// Weekly resets in 20h so expiry is AFTER reset (normal boost, not expires-before-reset).
		// Wait: make weekly reset in 3 days and expiry in 3.5 days? No, to be within 48h AND after reset:
		// weekly resets in 3 days -> 72h; expiry in 36h would be before reset.
		// Let's test weekly resets in 20h (time_saved=0.119) vs expiry in 24h -> boost 1.5x -> 0.1785.
		eval := EvaluateResetCardValue(ResetCardEvalInput{
			HasWeekly:              true,
			WeeklyUsedPercent:      100,
			WeeklyRemainingPercent: 0,
			WeeklyResetAt:          now.Add(20 * time.Hour),
			WeeklyPeriodSeconds:    defaultWeeklyPeriodSecs,
			AvailableCredits:       1,
			EarliestExpiry:         &exp,
			Now:                    now,
			Config:                 cfg,
		})
		if eval.ExpiresBeforeReset {
			t.Fatalf("expected ExpiresBeforeReset=false, got true")
		}
		if math.Abs(eval.ExpiryBoost-1.5) > 0.01 {
			t.Fatalf("expiry_boost = %.4f, want ~1.5", eval.ExpiryBoost)
		}
	})
}

func TestAutoResetRunnerScansAndConsumesEligibleCard(t *testing.T) {
	t.Parallel()
	now := time.Now().UTC()
	var consumes atomic.Int32
	var cooldowns atomic.Int32
	var inspectionTriggered atomic.Int32

	svc, _ := newTestCredentialsService(t, func(w http.ResponseWriter, r *http.Request) {
		switch r.URL.Path {
		case "/v0/management/auth-files":
			json.NewEncoder(w).Encode(map[string]any{
				"files": []any{
					map[string]any{
						"id":         "codex-1.json",
						"name":       "codex-1.json",
						"auth_index": "idx-codex-1",
						"provider":   "codex",
						"email":      "codex1@example.com",
						"disabled":   false,
					},
					map[string]any{
						"id":         "codex-excluded.json",
						"name":       "codex-excluded.json",
						"auth_index": "idx-excluded",
						"provider":   "codex",
						"email":      "excluded@example.com",
						"disabled":   false,
					},
				},
			})
		case "/v0/management/reset-quota":
			cooldowns.Add(1)
			json.NewEncoder(w).Encode(map[string]any{"status": "ok"})
		case "/v0/management/api-call":
			var req struct {
				AuthIndex string `json:"auth_index"`
				URL       string `json:"url"`
				Method    string `json:"method"`
			}
			json.NewDecoder(r.Body).Decode(&req)
			switch req.URL {
			case "https://chatgpt.com/backend-api/wham/usage":
				usageBody, _ := json.Marshal(map[string]any{
					"rate_limit": map[string]any{
						"primary_window": map[string]any{
							"used_percent":         100,
							"limit_window_seconds": 18000,
							"reset_at":             now.Add(4 * time.Hour).Unix(),
						},
						"secondary_window": map[string]any{
							"used_percent":         98,
							"limit_window_seconds": 604800,
							"reset_at":             now.Add(6 * 24 * time.Hour).Unix(),
						},
					},
				})
				json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": string(usageBody)})
			case credentialResetCreditsURL:
				json.NewEncoder(w).Encode(map[string]any{
					"status_code": 200,
					"body": map[string]any{
						"available_count": 2,
						"credits": []any{
							map[string]any{
								"id":         "card-1",
								"reset_type": "codex_rate_limits",
								"status":     "available",
								"expires_at": now.Add(10 * 24 * time.Hour).Format(time.RFC3339),
							},
						},
					},
				})
			case credentialResetCreditsURL + "/consume":
				consumes.Add(1)
				json.NewEncoder(w).Encode(map[string]any{"status_code": 200, "body": map[string]any{"code": "reset"}})
			default:
				http.Error(w, "unexpected url: "+req.URL, http.StatusNotFound)
			}
		default:
			http.Error(w, "unexpected path: "+r.URL.Path, http.StatusNotFound)
		}
	})
	svc.deps.TriggerInspectionCheck = func() { inspectionTriggered.Add(1) }

	runner := svc.ensureAutoResetRunner(context.Background())
	cfg := DefaultAutoResetConfig()
	cfg.Enabled = true
	cfg.MinValueRatio = 0.50
	cfg.ExcludedAuthIndexes = []string{"idx-excluded"}
	if _, err := runner.SaveConfig(context.Background(), cfg); err != nil {
		t.Fatalf("SaveConfig: %v", err)
	}

	runner.Scan(context.Background())

	if consumes.Load() != 1 {
		t.Fatalf("consumes = %d, want 1", consumes.Load())
	}
	if cooldowns.Load() != 1 {
		t.Fatalf("cooldowns = %d, want 1", cooldowns.Load())
	}
	if inspectionTriggered.Load() != 1 {
		t.Fatalf("inspectionTriggered = %d, want 1", inspectionTriggered.Load())
	}
	state := runner.State()
	if len(state.Events) != 1 || state.Events[0].Action != "auto_reset" || state.Events[0].AuthIndex != "idx-codex-1" {
		t.Fatalf("unexpected events: %+v", state.Events)
	}

	// Second scan immediately after must respect per-credential cooldown and not consume again.
	runner.Scan(context.Background())
	if consumes.Load() != 1 {
		t.Fatalf("expected cooldown to block second consume, got %d", consumes.Load())
	}
}
