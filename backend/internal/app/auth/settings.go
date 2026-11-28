package auth

import (
	"context"
	"database/sql"
	"net/http"
	"strings"
	"time"

	"cpa-pool/backend/internal/app/core"
)

type settingsUpdateRequest struct {
	UsageRetentionDays   *int     `json:"usage_retention_days"`
	UsageSnapshotTime    *string  `json:"usage_snapshot_time"`
	CLIProxyURL          *string  `json:"cliaproxy_url"`
	ModelRequestURL      *string  `json:"model_request_url"`
	ManagementKey        *string  `json:"management_key"`
	CollectorEnabled     *bool    `json:"collector_enabled"`
	QueueName            *string  `json:"queue_name"`
	BatchSize            *int     `json:"batch_size"`
	PollIntervalSeconds  *float64 `json:"poll_interval_seconds"`
	RetryIntervalSeconds *float64 `json:"retry_interval_seconds"`
	CPAEntryURL          *string  `json:"cpa_entry_url"`
}

func (s *Service) HandleSettings(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.rt.AdminUser(r.Context(), r); err != nil {
		return err
	}
	switch r.Method {
	case http.MethodGet:
		cfg, err := s.rt.LoadConfig(r.Context())
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, settingsResponse(cfg))
		return nil
	case http.MethodPut:
		var payload settingsUpdateRequest
		if err := core.DecodeJSON(r, &payload); err != nil {
			return err
		}
		cfg, err := s.rt.LoadConfig(r.Context())
		if err != nil {
			return err
		}
		if payload.CLIProxyURL != nil {
			value := strings.TrimRight(strings.TrimSpace(*payload.CLIProxyURL), "/")
			if value == "" {
				return core.ValidationError("不能为空")
			}
			cfg.Collector.CLIProxyURL = value
		}
		if payload.ModelRequestURL != nil {
			value, err := NormalizeModelRequestURL(*payload.ModelRequestURL)
			if err != nil {
				return err
			}
			cfg.ModelRequestURL = value
		}
		if payload.ManagementKey != nil {
			cfg.Collector.ManagementKey = strings.TrimSpace(*payload.ManagementKey)
		}
		if payload.CollectorEnabled != nil {
			cfg.Collector.Enabled = *payload.CollectorEnabled
		}
		if payload.QueueName != nil {
			value := strings.TrimSpace(*payload.QueueName)
			if value == "" {
				return core.ValidationError("不能为空")
			}
			cfg.Collector.QueueName = value
		}
		if payload.BatchSize != nil {
			if *payload.BatchSize < 1 || *payload.BatchSize > 1000 {
				return core.ValidationError("batch_size 超出范围")
			}
			cfg.Collector.BatchSize = *payload.BatchSize
		}
		if payload.PollIntervalSeconds != nil {
			if *payload.PollIntervalSeconds < 0.2 || *payload.PollIntervalSeconds > 3600 {
				return core.ValidationError("poll_interval_seconds 超出范围")
			}
			cfg.Collector.PollIntervalSeconds = *payload.PollIntervalSeconds
		}
		if payload.RetryIntervalSeconds != nil {
			if *payload.RetryIntervalSeconds < 1 || *payload.RetryIntervalSeconds > 3600 {
				return core.ValidationError("retry_interval_seconds 超出范围")
			}
			cfg.Collector.RetryIntervalSeconds = *payload.RetryIntervalSeconds
		}
		if payload.UsageRetentionDays != nil {
			if !ValidUsageRetentionDays(*payload.UsageRetentionDays) {
				return core.ValidationError("请求明细保存时间只能为 7、14 或 30 天")
			}
			cfg.UsageRetentionDays = *payload.UsageRetentionDays
		}
		if payload.UsageSnapshotTime != nil {
			if !ValidUsageSnapshotTime(*payload.UsageSnapshotTime) {
				return core.ValidationError("快照合并时间必须为 HH:mm 格式（00:00–23:59）")
			}
			cfg.UsageSnapshotTime = *payload.UsageSnapshotTime
		}
		if payload.CPAEntryURL != nil {
			cfg.CPAEntryURL = *payload.CPAEntryURL
		}
		if payload.CLIProxyURL != nil || payload.ManagementKey != nil {
			s.rt.ClearCPAVersionCache()
		}
		if err := s.rt.SaveConfig(r.Context(), cfg); err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, settingsResponse(cfg))
		return nil
	default:
		return core.MethodNotAllowed()
	}
}

func ValidUsageRetentionDays(days int) bool {
	return days == 7 || days == 14 || days == 30
}

func ValidUsageSnapshotTime(value string) bool {
	parsed, err := time.Parse("15:04", value)
	return err == nil && len(value) == 5 && parsed.Format("15:04") == value
}

func settingsResponse(cfg core.AppConfig) map[string]any {
	collector := cfg.Collector
	return map[string]any{
		"usage_retention_days":   cfg.UsageRetentionDays,
		"usage_snapshot_time":    cfg.UsageSnapshotTime,
		"cliaproxy_url":          collector.CLIProxyURL,
		"model_request_url":      cfg.ModelRequestURL,
		"management_key":         collector.ManagementKey,
		"management_key_set":     strings.TrimSpace(collector.ManagementKey) != "",
		"collector_enabled":      collector.Enabled,
		"queue_name":             collector.QueueName,
		"batch_size":             collector.BatchSize,
		"poll_interval_seconds":  collector.PollIntervalSeconds,
		"retry_interval_seconds": collector.RetryIntervalSeconds,
		"cpa_entry_url":          cfg.CPAEntryURL,
	}
}

// HandleUISettings exposes the navigation flags the admin shell needs without
// returning secrets such as the management key.
func (s *Service) HandleUISettings(w http.ResponseWriter, r *http.Request) error {
	if err := core.RequireMethod(r, http.MethodGet); err != nil {
		return err
	}
	if _, err := s.rt.AdminUser(r.Context(), r); err != nil {
		return err
	}
	cfg, err := s.rt.LoadConfig(r.Context())
	if err != nil {
		return err
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{
		"cpa_entry_url": cfg.CPAEntryURL,
		"cpa_version":   s.rt.ResolveCPAVersion(r.Context(), cfg, false),
	})
	return nil
}

type CollectorState struct {
	Running          bool
	LastPollAt       *time.Time
	LastSuccessAt    *time.Time
	LastError        *string
	RemoteEnabled    *bool
	RecordsCollected int
}

func (s *Service) HandleCollectorStatus(w http.ResponseWriter, r *http.Request) error {
	if err := core.RequireMethod(r, http.MethodGet); err != nil {
		return err
	}
	if _, err := s.rt.AdminUser(r.Context(), r); err != nil {
		return err
	}
	state, err := s.CollectorState(r.Context())
	if err != nil {
		return err
	}
	cfg, err := s.rt.LoadConfig(r.Context())
	if err != nil {
		return err
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{
		"enabled":                cfg.Collector.Enabled,
		"running":                state.Running,
		"queue_name":             cfg.Collector.QueueName,
		"batch_size":             cfg.Collector.BatchSize,
		"poll_interval_seconds":  cfg.Collector.PollIntervalSeconds,
		"retry_interval_seconds": cfg.Collector.RetryIntervalSeconds,
		"last_poll_at":           state.LastPollAt,
		"last_success_at":        state.LastSuccessAt,
		"last_error":             state.LastError,
		"remote_enabled":         state.RemoteEnabled,
		"records_collected":      state.RecordsCollected,
		"cpa_version":            s.rt.ResolveCPAVersion(r.Context(), cfg, true),
	})
	return nil
}

func (s *Service) CollectorState(ctx context.Context) (CollectorState, error) {
	_, err := s.rt.DB.ExecContext(ctx, `INSERT OR IGNORE INTO collector_state (id, running, records_collected, updated_at) VALUES (1, 0, 0, ?)`, core.DBTime(time.Now()))
	if err != nil {
		return CollectorState{}, err
	}
	var state CollectorState
	var lastPoll, lastSuccess, lastError sql.NullString
	var remote sql.NullBool
	err = s.rt.DB.QueryRowContext(ctx, `SELECT running, CAST(last_poll_at AS TEXT), CAST(last_success_at AS TEXT), last_error, remote_enabled, records_collected FROM collector_state WHERE id = 1`).Scan(&state.Running, &lastPoll, &lastSuccess, &lastError, &remote, &state.RecordsCollected)
	if err != nil {
		return CollectorState{}, err
	}
	state.LastPollAt = core.TimePtr(lastPoll)
	state.LastSuccessAt = core.TimePtr(lastSuccess)
	state.LastError = core.NullableString(lastError)
	if remote.Valid {
		value := remote.Bool
		state.RemoteEnabled = &value
	}
	return state, nil
}
