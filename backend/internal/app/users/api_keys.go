package users

import (
	"context"
	"cpa-pool/backend/internal/app/core"
	"database/sql"
	"database/sql/driver"
	"errors"
	"log"
	"strings"
	"time"
)

const maxAPIKeyLength = 400

func normalizeCustomAPIKey(value string) (string, error) {
	value = strings.TrimSpace(value)
	if len(value) > maxAPIKeyLength {
		return "", core.ValidationError("API KEY 不能超过 400 个字符")
	}
	for _, char := range value {
		if char < '!' || char > '~' {
			return "", core.ValidationError("API KEY 只能包含可见 ASCII 字符，不能包含空格或控制字符")
		}
	}
	return value, nil
}

func (s *Service) createAPIKeyForUser(ctx context.Context, userID int, username string, payload apiKeyPayload) (UserApiKeySummary, error) {
	s.rt.UsageMu.Lock()
	defer s.rt.UsageMu.Unlock()
	limit, err := core.NormalizedQuotaAmount(payload.LimitUSD)
	if err != nil {
		return UserApiKeySummary{}, err
	}
	if payload.Description == nil || strings.TrimSpace(*payload.Description) == "" {
		return UserApiKeySummary{}, core.ValidationError("API KEY 描述不能为空")
	}
	description := strings.TrimSpace(*payload.Description)
	apiKey, err := normalizeCustomAPIKey(payload.APIKey)
	if err != nil {
		return UserApiKeySummary{}, err
	}
	custom := apiKey != ""
	if _, err := s.getActiveUser(ctx, userID); err != nil {
		return UserApiKeySummary{}, err
	}
	if err := s.ensureUserQuotaReadyForKeys(ctx, userID); err != nil {
		return UserApiKeySummary{}, err
	}
	if !custom {
		apiKey, err = s.generateUniqueAPIKey(ctx)
		if err != nil {
			return UserApiKeySummary{}, err
		}
	}
	cfg, err := s.rt.APIKeySyncConfig(ctx)
	if err != nil {
		return UserApiKeySummary{}, err
	}
	apiKeyHash := core.HashAPIKey(apiKey)
	err = s.withAPIKeyTransaction(ctx, func(tx *sql.Tx) (func(context.Context) error, error) {
		if err := checkAPIKeyCapacity(ctx, tx, userID); err != nil {
			return nil, err
		}
		now := core.DBTime(time.Now())
		quotaID, err := s.ensureAPIKeyQuotaTx(ctx, tx, apiKeyHash)
		if err != nil {
			return nil, err
		}
		if err := s.setAPIKeyLimitTx(ctx, tx, quotaID, limit); err != nil {
			return nil, err
		}
		result, err := tx.ExecContext(ctx, `
			INSERT INTO user_api_keys (api_key_hash, user_id, api_key, description, created_at, updated_at)
			VALUES (?, ?, ?, ?, ?, ?) ON CONFLICT(api_key_hash) DO NOTHING
		`, apiKeyHash, userID, apiKey, description, now, now)
		if err != nil {
			return nil, err
		}
		if affected, err := result.RowsAffected(); err != nil {
			return nil, err
		} else if affected == 0 {
			return nil, core.ConflictError("API KEY 已存在，请使用其他值")
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET updated_at = ? WHERE id = ?`, now, userID); err != nil {
			return nil, err
		}
		var exhausted bool
		if err := tx.QueryRowContext(ctx, `SELECT limit_usd IS NOT NULL AND used_usd >= limit_usd FROM api_key_quotas WHERE id=?`, quotaID).Scan(&exhausted); err != nil {
			return nil, err
		}
		if exhausted {
			return s.removeRemoteAPIKeyForMutation(ctx, cfg, apiKeyHash)
		}
		if custom {
			return s.rt.ReplaceRemoteAPIKey(ctx, cfg, "", apiKey)
		}
		if err := s.rt.AddRemoteAPIKeyWithConfig(ctx, cfg, apiKey); err != nil {
			return nil, err
		}
		return func(rollbackCtx context.Context) error {
			return s.rt.RemoveRemoteAPIKeyHashWithConfig(rollbackCtx, cfg, apiKeyHash)
		}, nil
	})
	if err != nil {
		return UserApiKeySummary{}, err
	}
	s.rt.BumpUsageRev()
	s.rt.NotifyRouterDirty(ctx)
	summary, err := s.keySummaryByHash(ctx, apiKeyHash, &apiKey)
	summary.UserName = &username
	return summary, err
}

func (s *Service) updateCurrentUserAPIKey(ctx context.Context, user *core.AuthUser, apiKeyHash string, payload apiKeyPayload) (UserApiKeySummary, error) {
	s.rt.UsageMu.Lock()
	defer s.rt.UsageMu.Unlock()
	existing, err := s.getAPIKey(ctx, apiKeyHash)
	if err != nil {
		return UserApiKeySummary{}, err
	}
	if existing.UserID != user.ID {
		return UserApiKeySummary{}, core.NotFoundError("API KEY 不存在")
	}
	if payload.Description != nil && strings.TrimSpace(*payload.Description) == "" {
		return UserApiKeySummary{}, core.ValidationError("API KEY 描述不能为空")
	}
	apiKey, err := normalizeCustomAPIKey(payload.APIKey)
	if err != nil {
		return UserApiKeySummary{}, err
	}
	nextHash := apiKeyHash
	if apiKey != "" {
		nextHash = core.HashAPIKey(apiKey)
	}
	changingKey := nextHash != apiKeyHash
	var cfg core.AppConfig
	if changingKey {
		if err := s.ensureUserQuotaReadyForKeys(ctx, user.ID); err != nil {
			return UserApiKeySummary{}, err
		}
		cfg, err = s.rt.APIKeySyncConfig(ctx)
		if err != nil {
			return UserApiKeySummary{}, err
		}
	}
	err = s.withAPIKeyTransaction(ctx, func(tx *sql.Tx) (func(context.Context) error, error) {
		var description string
		err := tx.QueryRowContext(ctx, `SELECT description FROM user_api_keys WHERE user_id = ? AND api_key_hash = ?`, user.ID, apiKeyHash).Scan(&description)
		if errors.Is(err, sql.ErrNoRows) {
			return nil, core.NotFoundError("API KEY 不存在")
		}
		if err != nil {
			return nil, err
		}
		if payload.Description != nil {
			description = strings.TrimSpace(*payload.Description)
		}
		now := core.DBTime(time.Now())
		if changingKey {
			var count int
			if err := tx.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_api_keys WHERE api_key_hash = ?`, nextHash).Scan(&count); err != nil {
				return nil, err
			}
			if count != 0 {
				return nil, core.ConflictError("API KEY 已存在，请使用其他值")
			}
			if err := s.rotateAPIKeyQuotaTx(ctx, tx, apiKeyHash, nextHash); err != nil {
				return nil, err
			}
			_, err = tx.ExecContext(ctx, `UPDATE user_api_keys SET api_key_hash = ?, api_key = ?, description = ?, updated_at = ? WHERE user_id = ? AND api_key_hash = ?`, nextHash, apiKey, description, now, user.ID, apiKeyHash)
		} else {
			_, err = tx.ExecContext(ctx, `UPDATE user_api_keys SET description = ?, updated_at = ? WHERE user_id = ? AND api_key_hash = ?`, description, now, user.ID, apiKeyHash)
		}
		if err != nil {
			return nil, err
		}
		if _, err := tx.ExecContext(ctx, `UPDATE users SET updated_at = ? WHERE id = ?`, now, user.ID); err != nil {
			return nil, err
		}
		if changingKey {
			if existing.Quota.Exhausted {
				return s.removeRemoteAPIKeyForMutation(ctx, cfg, apiKeyHash)
			}
			return s.rt.ReplaceRemoteAPIKey(ctx, cfg, apiKeyHash, apiKey)
		}
		return nil, nil
	})
	if err != nil {
		return UserApiKeySummary{}, err
	}
	s.rt.BumpUsageRev()
	if changingKey {
		s.rt.NotifyRouterDirty(ctx)
	}
	summary, err := s.keySummaryByHash(ctx, nextHash, nil)
	name := user.Username
	summary.UserName = &name
	return summary, err
}

// Only remote operations are performed here: the caller may own the sole DB connection.
func (s *Service) removeRemoteAPIKeyForMutation(ctx context.Context, cfg core.AppConfig, hash string) (func(context.Context) error, error) {
	s.rt.RemoteKeysMu.Lock()
	defer s.rt.RemoteKeysMu.Unlock()
	keys, err := s.rt.RemoteAPIKeys(ctx, cfg)
	if err != nil {
		return nil, err
	}
	next := make([]string, 0, len(keys))
	for _, key := range keys {
		if core.HashAPIKey(key) != hash {
			next = append(next, key)
		}
	}
	if len(next) == len(keys) {
		return nil, nil
	}
	undo := func(rollbackCtx context.Context) error {
		s.rt.RemoteKeysMu.Lock()
		defer s.rt.RemoteKeysMu.Unlock()
		return s.rt.PutRemoteAPIKeys(rollbackCtx, cfg, keys)
	}
	return undo, s.rt.PutRemoteAPIKeys(ctx, cfg, next)
}

// Hold the single SQLite connection through sync and compensation so another
// local mutation cannot race a rollback. Callbacks must use tx, not s.rt.DB.
func (s *Service) withAPIKeyTransaction(ctx context.Context, mutate func(*sql.Tx) (func(context.Context) error, error)) error {
	conn, err := s.rt.DB.Conn(ctx)
	if err != nil {
		return err
	}
	defer conn.Close()
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return err
	}
	defer tx.Rollback()
	undoRemote, err := mutate(tx)
	if err == nil {
		err = tx.Commit()
		if err != nil {
			// SQLite can leave a transaction open after a failed COMMIT, while
			// sql.Tx is already done. Discard that connection after compensation.
			defer conn.Raw(func(any) error { return driver.ErrBadConn })
		}
	}
	if err == nil {
		return nil
	}
	_ = tx.Rollback()
	if undoRemote != nil {
		rollbackCtx, cancel := context.WithTimeout(context.WithoutCancel(ctx), core.APIKeySyncTimeout)
		defer cancel()
		if rollbackErr := undoRemote(rollbackCtx); rollbackErr != nil {
			log.Printf("API key sync rollback failed: %v", rollbackErr)
			return core.ValidationError("API KEY 保存失败，且 CPA 回滚失败，请联系管理员检查密钥配置")
		}
	}
	return err
}
