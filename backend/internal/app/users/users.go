package users

import (
	"context"
	"crypto/rand"
	"database/sql"
	"errors"
	"math/big"
	"net/http"
	"sort"
	"strings"
	"time"

	"cpa-pool/backend/internal/app/core"
)

const generatedAPIKeyPrefix = "sk-"
const generatedAPIKeyLength = 52
const generatedAPIKeyAlphabet = "abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789"

type userPayload struct {
	Username string  `json:"username"`
	Password *string `json:"password"`
	IsAdmin  bool    `json:"is_admin"`
	Nickname string  `json:"nickname"`
}

type userAPIKeyBindPayload struct {
	APIKey      *string `json:"api_key"`
	APIKeyHash  *string `json:"api_key_hash"`
	Description string  `json:"description"`
}

type apiKeyPayload struct {
	LimitUSD    *float64 `json:"limit_usd"`
	APIKey      string   `json:"api_key"`
	Description *string  `json:"description"`
}

type apiKeyQuotaPayload struct {
	LimitUSD *float64 `json:"limit_usd"`
}

type UserAPIKey struct {
	Quota       APIKeyQuotaStatus
	APIKeyHash  string
	UserID      int
	APIKey      *string
	Description string
	CreatedAt   *time.Time
	UpdatedAt   *time.Time
}

type UserApiKeySummary struct {
	Quota                 APIKeyQuotaStatus `json:"quota"`
	APIKeyHash            string            `json:"api_key_hash"`
	APIKey                *string           `json:"api_key"`
	Description           string            `json:"description"`
	UserID                *int              `json:"user_id"`
	UserName              *string           `json:"user_name"`
	CreatedAt             *time.Time        `json:"created_at"`
	UpdatedAt             *time.Time        `json:"updated_at"`
	Records               int               `json:"records"`
	SuccessRecords        int               `json:"success_records"`
	FailedRecords         int               `json:"failed_records"`
	TotalTokens           int               `json:"total_tokens"`
	TodayRecords          int               `json:"today_records"`
	TodaySuccessRecords   int               `json:"today_success_records"`
	TodayFailedRecords    int               `json:"today_failed_records"`
	TodayInputTokens      int               `json:"today_input_tokens"`
	TodayOutputTokens     int               `json:"today_output_tokens"`
	TodayCachedTokens     int               `json:"today_cached_tokens"`
	TodayReasoningTokens  int               `json:"today_reasoning_tokens"`
	TodayTotalTokens      int               `json:"today_total_tokens"`
	TodayEstimatedCostUSD float64           `json:"today_estimated_cost_usd"`
	TodayUnpricedRecords  int               `json:"today_unpriced_records"`
	FirstSeenAt           *time.Time        `json:"first_seen_at"`
	LastSeenAt            *time.Time        `json:"last_seen_at"`
	LastProvider          *string           `json:"last_provider"`
	LastModel             *string           `json:"last_model"`
	Providers             []string          `json:"providers"`
	Models                []string          `json:"models"`
}

type UserSummaryResponse struct {
	ID                    int                  `json:"id"`
	Username              string               `json:"username"`
	IsAdmin               bool                 `json:"is_admin"`
	Nickname              string               `json:"nickname"`
	DisabledAt            *time.Time           `json:"disabled_at"`
	PasswordSet           bool                 `json:"password_set"`
	CreatedAt             time.Time            `json:"created_at"`
	UpdatedAt             time.Time            `json:"updated_at"`
	APIKeys               []UserApiKeySummary  `json:"api_keys"`
	KeyCount              int                  `json:"key_count"`
	Records               int                  `json:"records"`
	SuccessRecords        int                  `json:"success_records"`
	FailedRecords         int                  `json:"failed_records"`
	TotalTokens           int                  `json:"total_tokens"`
	TodayRecords          int                  `json:"today_records"`
	TodaySuccessRecords   int                  `json:"today_success_records"`
	TodayFailedRecords    int                  `json:"today_failed_records"`
	TodayInputTokens      int                  `json:"today_input_tokens"`
	TodayOutputTokens     int                  `json:"today_output_tokens"`
	TodayCachedTokens     int                  `json:"today_cached_tokens"`
	TodayReasoningTokens  int                  `json:"today_reasoning_tokens"`
	TodayTotalTokens      int                  `json:"today_total_tokens"`
	TodayEstimatedCostUSD float64              `json:"today_estimated_cost_usd"`
	TodayUnpricedRecords  int                  `json:"today_unpriced_records"`
	FirstSeenAt           *time.Time           `json:"first_seen_at"`
	LastSeenAt            *time.Time           `json:"last_seen_at"`
	LastProvider          *string              `json:"last_provider"`
	LastModel             *string              `json:"last_model"`
	Providers             []string             `json:"providers"`
	Models                []string             `json:"models"`
	Plans                 []core.UserPlanBrief `json:"plans"`
}

func (s *Service) handleUsers(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.rt.AdminUser(r.Context(), r); err != nil {
		return err
	}
	switch r.Method {
	case http.MethodGet:
		users, err := s.listUsers(r.Context())
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, users)
		return nil
	case http.MethodPost:
		var payload userPayload
		if err := core.DecodeJSON(r, &payload); err != nil {
			return err
		}
		user, err := s.createUser(r.Context(), payload)
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, user)
		return nil
	default:
		return core.MethodNotAllowed()
	}
}

func (s *Service) handleUserByPath(w http.ResponseWriter, r *http.Request) error {
	if _, err := s.rt.AdminUser(r.Context(), r); err != nil {
		return err
	}
	parts := core.SplitPath(r.URL.Path, "/api/users/")
	if len(parts) == 3 && parts[0] == "unbound-api-keys" && parts[2] == "bind" {
		return s.handleBindUnboundAPIKey(w, r, parts[1])
	}
	if len(parts) == 2 && parts[0] == "unbound-api-keys" {
		return s.handleDeleteUnboundAPIKey(w, r, parts[1])
	}
	if len(parts) == 1 && parts[0] == "unbound-api-keys" {
		return s.handleUnboundAPIKeys(w, r)
	}
	if len(parts) == 1 && parts[0] == "observed-api-keys" {
		if err := core.RequireMethod(r, http.MethodGet); err != nil {
			return err
		}
		keys, err := s.keySummaries(r.Context())
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, keys)
		return nil
	}
	if len(parts) < 1 {
		return core.NotFoundError("Not Found")
	}
	userID, err := core.ParseIntPath(parts[0])
	if err != nil {
		return err
	}
	if len(parts) == 1 {
		switch r.Method {
		case http.MethodPut:
			var payload userPayload
			if err := core.DecodeJSON(r, &payload); err != nil {
				return err
			}
			user, err := s.updateUser(r.Context(), userID, payload)
			if err != nil {
				return err
			}
			core.WriteJSON(w, http.StatusOK, user)
			return nil
		case http.MethodDelete:
			if err := s.disableUser(r.Context(), userID); err != nil {
				return err
			}
			core.WriteNoContent(w)
			return nil
		default:
			return core.MethodNotAllowed()
		}
	}
	if len(parts) == 2 && parts[1] == "disable" {
		if err := core.RequireMethod(r, http.MethodPost); err != nil {
			return err
		}
		if err := s.disableUser(r.Context(), userID); err != nil {
			return err
		}
		core.WriteNoContent(w)
		return nil
	}
	if len(parts) == 2 && parts[1] == "enable" {
		if err := core.RequireMethod(r, http.MethodPost); err != nil {
			return err
		}
		if err := s.enableUser(r.Context(), userID); err != nil {
			return err
		}
		core.WriteNoContent(w)
		return nil
	}
	if len(parts) == 2 && parts[1] == "api-keys" {
		if err := core.RequireMethod(r, http.MethodPost); err != nil {
			return err
		}
		var payload userAPIKeyBindPayload
		if err := core.DecodeJSON(r, &payload); err != nil {
			return err
		}
		summary, err := s.bindUserAPIKey(r.Context(), userID, payload)
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, summary)
		return nil
	}
	if len(parts) == 3 && parts[1] == "api-keys" {
		if err := core.RequireMethod(r, http.MethodDelete); err != nil {
			return err
		}
		if err := s.unbindUserAPIKey(r.Context(), userID, parts[2]); err != nil {
			return err
		}
		core.WriteNoContent(w)
		return nil
	}
	return core.NotFoundError("Not Found")
}

func (s *Service) handleCurrentUserAPIKeys(w http.ResponseWriter, r *http.Request) error {
	user, err := s.rt.ReadyUser(r.Context(), r)
	if err != nil {
		return err
	}
	switch r.Method {
	case http.MethodGet:
		keys, err := s.currentUserAPIKeys(r.Context(), user)
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, keys)
		return nil
	case http.MethodPost:
		var payload apiKeyPayload
		if err := core.DecodeJSON(r, &payload); err != nil {
			return err
		}
		summary, err := s.createAPIKeyForUser(r.Context(), user.ID, user.Username, payload)
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, summary)
		return nil
	default:
		return core.MethodNotAllowed()
	}
}

func (s *Service) handleCurrentUserAPIKeyByHash(w http.ResponseWriter, r *http.Request) error {
	user, err := s.rt.ReadyUser(r.Context(), r)
	if err != nil {
		return err
	}
	parts := core.SplitPath(r.URL.Path, "/api/api-keys/")
	if len(parts) == 2 && parts[1] == "quota" {
		if err := core.RequireMethod(r, http.MethodPut); err != nil {
			return err
		}
		var payload apiKeyQuotaPayload
		if err := core.DecodeJSON(r, &payload); err != nil {
			return err
		}
		summary, err := s.updateAPIKeyQuota(r.Context(), user.ID, parts[0], payload.LimitUSD)
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, summary)
		return nil
	}
	if len(parts) != 1 {
		return core.NotFoundError("API KEY 不存在")
	}
	apiKeyHash := parts[0]
	if apiKeyHash == "" {
		return core.NotFoundError("API KEY 不存在")
	}
	switch r.Method {
	case http.MethodPut:
		var payload apiKeyPayload
		if err := core.DecodeJSON(r, &payload); err != nil {
			return err
		}
		summary, err := s.updateCurrentUserAPIKey(r.Context(), user, apiKeyHash, payload)
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, summary)
		return nil
	case http.MethodDelete:
		if err := s.deleteCurrentUserAPIKey(r.Context(), user, apiKeyHash); err != nil {
			return err
		}
		core.WriteNoContent(w)
		return nil
	default:
		return core.MethodNotAllowed()
	}
}

func (s *Service) listUsers(ctx context.Context) ([]UserSummaryResponse, error) {
	if err := s.deps.Auth.EnsureUsersInitialized(ctx); err != nil {
		return nil, err
	}
	users, err := s.allUsers(ctx)
	if err != nil {
		return nil, err
	}
	keys, err := s.keySummaries(ctx)
	if err != nil {
		return nil, err
	}
	usage, err := s.userUsageSummaries(ctx)
	if err != nil {
		return nil, err
	}
	keysByUser := map[int][]UserApiKeySummary{}
	for _, key := range keys {
		if key.UserID != nil {
			keysByUser[*key.UserID] = append(keysByUser[*key.UserID], key)
		}
	}
	plansByUser, err := s.deps.LoadUserPlansBriefMap(ctx)
	if err != nil {
		return nil, err
	}
	responses := make([]UserSummaryResponse, 0, len(users))
	for _, user := range users {
		responses = append(responses, userSummaryResponse(user, keysByUser[user.ID], usage[user.Username], plansByUser[user.ID]))
	}
	sort.Slice(responses, func(i, j int) bool { return responses[i].ID < responses[j].ID })
	return responses, nil
}

func (s *Service) createUser(ctx context.Context, payload userPayload) (UserSummaryResponse, error) {
	if err := s.deps.Auth.EnsureUsersInitialized(ctx); err != nil {
		return UserSummaryResponse{}, err
	}
	username := strings.TrimSpace(payload.Username)
	nickname := strings.TrimSpace(payload.Nickname)
	if username == "" || nickname == "" {
		return UserSummaryResponse{}, core.ValidationError("账号和昵称不能为空")
	}
	if payload.Password == nil || strings.TrimSpace(*payload.Password) == "" {
		return UserSummaryResponse{}, core.ValidationError("密码不能为空")
	}
	if err := s.ensureUsernameAvailable(ctx, username, nil); err != nil {
		return UserSummaryResponse{}, err
	}
	salt, err := core.CreateSalt()
	if err != nil {
		return UserSummaryResponse{}, err
	}
	now := core.DBTime(time.Now())
	result, err := s.rt.DB.ExecContext(ctx, `
		INSERT INTO users (username, password_hash, password_salt, is_admin, nickname, created_at, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?)
	`, username, core.HashPassword(*payload.Password, salt), salt, payload.IsAdmin, nickname, now, now)
	if err != nil {
		return UserSummaryResponse{}, err
	}
	id, _ := result.LastInsertId()
	user, err := s.getUser(ctx, int(id))
	if err != nil {
		return UserSummaryResponse{}, err
	}
	return userSummaryResponse(user, nil, emptyUserUsageSummary(), nil), nil
}

func (s *Service) updateUser(ctx context.Context, id int, payload userPayload) (UserSummaryResponse, error) {
	user, err := s.getUser(ctx, id)
	if err != nil {
		return UserSummaryResponse{}, err
	}
	username := strings.TrimSpace(payload.Username)
	if username != user.Username {
		return UserSummaryResponse{}, core.ConflictError("账号不允许修改")
	}
	firstID, err := s.deps.Auth.FirstActiveUserID(ctx)
	if err != nil {
		return UserSummaryResponse{}, err
	}
	if firstID != nil && user.ID == *firstID && !payload.IsAdmin {
		return UserSummaryResponse{}, core.ConflictError("第一个管理员账号不能取消管理员权限")
	}
	nickname := strings.TrimSpace(payload.Nickname)
	if nickname == "" {
		return UserSummaryResponse{}, core.ValidationError("昵称不能为空")
	}
	if payload.Password != nil && strings.TrimSpace(*payload.Password) != "" {
		salt, err := core.CreateSalt()
		if err != nil {
			return UserSummaryResponse{}, err
		}
		_, err = s.rt.DB.ExecContext(ctx, `UPDATE users SET nickname = ?, is_admin = ?, password_hash = ?, password_salt = ?, updated_at = ? WHERE id = ?`, nickname, payload.IsAdmin, core.HashPassword(*payload.Password, salt), salt, core.DBTime(time.Now()), id)
		if err != nil {
			return UserSummaryResponse{}, err
		}
	} else {
		_, err = s.rt.DB.ExecContext(ctx, `UPDATE users SET nickname = ?, is_admin = ?, updated_at = ? WHERE id = ?`, nickname, payload.IsAdmin, core.DBTime(time.Now()), id)
		if err != nil {
			return UserSummaryResponse{}, err
		}
	}
	s.rt.BumpUsageRev()
	users, err := s.listUsers(ctx)
	if err != nil {
		return UserSummaryResponse{}, err
	}
	for _, item := range users {
		if item.ID == id {
			return item, nil
		}
	}
	return UserSummaryResponse{}, core.NotFoundError("用户不存在")
}

func (s *Service) disableUser(ctx context.Context, id int) error {
	s.rt.UsageMu.Lock()
	defer s.rt.UsageMu.Unlock()
	user, err := s.getUser(ctx, id)
	if err != nil {
		return err
	}
	if user.ID == 1 {
		return core.ConflictError("第一个用户不能禁用")
	}
	keys, err := s.userAPIKeys(ctx, id)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if err := s.rt.RemoveRemoteAPIKeyHash(ctx, key.APIKeyHash); err != nil {
			return err
		}
	}
	_, err = s.rt.DB.ExecContext(ctx, `UPDATE users SET disabled_at = ?, updated_at = ? WHERE id = ?`, core.DBTime(time.Now()), core.DBTime(time.Now()), id)
	if err == nil {
		s.rt.NotifyRouterDirty(ctx)
	}
	return err
}

func (s *Service) enableUser(ctx context.Context, id int) error {
	s.rt.UsageMu.Lock()
	defer s.rt.UsageMu.Unlock()
	user, err := s.getUser(ctx, id)
	if err != nil {
		return err
	}
	if user.DisabledAt == nil {
		return nil
	}
	keys, err := s.userAPIKeys(ctx, id)
	if err != nil {
		return err
	}
	for _, key := range keys {
		if key.Quota.Exhausted {
			continue
		}
		if key.APIKey == nil {
			return core.ConflictError("存在无法恢复的 API KEY，请重新绑定后再启用")
		}
	}
	restored := []string{}
	for _, key := range keys {
		if key.Quota.Exhausted {
			continue
		}
		if key.APIKey == nil {
			continue
		}
		if err := s.rt.AddRemoteAPIKey(ctx, *key.APIKey); err != nil {
			for _, hash := range restored {
				_ = s.rt.RemoveRemoteAPIKeyHash(ctx, hash)
			}
			return err
		}
		restored = append(restored, key.APIKeyHash)
	}
	_, err = s.rt.DB.ExecContext(ctx, `UPDATE users SET disabled_at = NULL, updated_at = ? WHERE id = ?`, core.DBTime(time.Now()), id)
	if err == nil {
		s.rt.NotifyRouterDirty(ctx)
	}
	return err
}

func (s *Service) bindUserAPIKey(ctx context.Context, userID int, payload userAPIKeyBindPayload) (UserApiKeySummary, error) {
	s.rt.UsageMu.Lock()
	defer s.rt.UsageMu.Unlock()
	user, err := s.getActiveUser(ctx, userID)
	if err != nil {
		return UserApiKeySummary{}, err
	}
	if err := s.ensureUserQuotaReadyForKeys(ctx, user.ID); err != nil {
		return UserApiKeySummary{}, err
	}
	description := strings.TrimSpace(payload.Description)
	if description == "" {
		return UserApiKeySummary{}, core.ValidationError("API KEY 描述不能为空")
	}
	var apiKeyHash string
	if payload.APIKeyHash != nil {
		apiKeyHash = strings.TrimSpace(*payload.APIKeyHash)
	}
	var apiKey *string
	if payload.APIKey != nil {
		normalized := strings.TrimSpace(*payload.APIKey)
		if normalized == "" {
			return UserApiKeySummary{}, core.ValidationError("API KEY 不能为空")
		}
		apiKey = &normalized
		calculated := core.HashAPIKey(normalized)
		if apiKeyHash != "" && calculated != apiKeyHash {
			return UserApiKeySummary{}, core.ConflictError("API KEY 与 API KEY 标识不匹配")
		}
		apiKeyHash = calculated
	}
	if apiKeyHash == "" {
		return UserApiKeySummary{}, core.ValidationError("API KEY 或 API KEY 标识不能为空")
	}
	if apiKey == nil {
		existing, err := s.getAPIKey(ctx, apiKeyHash)
		if err != nil {
			return UserApiKeySummary{}, core.NotFoundError("未找到完整 API KEY，请粘贴原始 API KEY")
		}
		apiKey = existing.APIKey
	}
	if apiKey == nil {
		return UserApiKeySummary{}, core.NotFoundError("未找到完整 API KEY，请粘贴原始 API KEY")
	}
	if err := s.upsertUserAPIKey(ctx, user.ID, apiKeyHash, *apiKey, description); err != nil {
		return UserApiKeySummary{}, err
	}
	s.rt.BumpUsageRev()
	s.rt.NotifyRouterDirty(ctx)
	return s.keySummaryByHash(ctx, apiKeyHash, nil)
}

func (s *Service) unbindUserAPIKey(ctx context.Context, userID int, apiKeyHash string) error {
	s.rt.UsageMu.Lock()
	defer s.rt.UsageMu.Unlock()
	return s.removeUserAPIKey(ctx, userID, apiKeyHash)
}

// Quota identities and old hash aliases survive removal of the active binding.
func (s *Service) removeUserAPIKey(ctx context.Context, userID int, apiKeyHash string) error {
	existing, err := s.getAPIKey(ctx, apiKeyHash)
	if err != nil {
		return err
	}
	if existing.UserID != userID {
		return core.NotFoundError("API KEY 不存在")
	}
	cfg, err := s.rt.APIKeySyncConfig(ctx)
	if err != nil {
		return err
	}
	err = s.withAPIKeyTransaction(ctx, func(tx *sql.Tx) (func(context.Context) error, error) {
		undo, err := s.removeRemoteAPIKeyForMutation(ctx, cfg, apiKeyHash)
		if err != nil {
			return undo, err
		}
		if _, err := tx.ExecContext(ctx, `DELETE FROM user_api_keys WHERE user_id=? AND api_key_hash=?`, userID, apiKeyHash); err != nil {
			return undo, err
		}
		return undo, nil
	})
	if err == nil {
		s.rt.BumpUsageRev()
		s.rt.NotifyRouterDirty(ctx)
	}
	return err
}

func (s *Service) currentUserAPIKeys(ctx context.Context, user *core.AuthUser) ([]UserApiKeySummary, error) {
	keys, err := s.keySummaries(ctx)
	if err != nil {
		return nil, err
	}
	var result []UserApiKeySummary
	for _, key := range keys {
		if key.UserID != nil && *key.UserID == user.ID {
			name := user.Username
			key.UserName = &name
			result = append(result, key)
		}
	}
	return result, nil
}

func (s *Service) deleteCurrentUserAPIKey(ctx context.Context, user *core.AuthUser, apiKeyHash string) error {
	s.rt.UsageMu.Lock()
	defer s.rt.UsageMu.Unlock()
	return s.removeUserAPIKey(ctx, user.ID, apiKeyHash)
}

const maxAPIKeysPerUser = 20

func checkAPIKeyCapacity(ctx context.Context, tx *sql.Tx, userID int) error {
	var existing int
	if err := tx.QueryRowContext(ctx, `
		SELECT COUNT(*) FROM user_api_keys WHERE user_id = ?
	`, userID).Scan(&existing); err != nil {
		return err
	}
	if existing >= maxAPIKeysPerUser {
		return core.ConflictError("每个用户最多可持有 20 个 API 密钥")
	}
	return nil
}

func (s *Service) upsertUserAPIKey(ctx context.Context, userID int, apiKeyHash, apiKey, description string) error {
	now := core.DBTime(time.Now())
	status, err := s.apiKeyQuotaStatus(ctx, apiKeyHash)
	if err != nil {
		return err
	}
	var cfg core.AppConfig
	if status.Exhausted {
		cfg, err = s.rt.APIKeySyncConfig(ctx)
		if err != nil {
			return err
		}
	}
	return s.withAPIKeyTransaction(ctx, func(tx *sql.Tx) (func(context.Context) error, error) {
		var alreadyBound bool
		if err := tx.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM user_api_keys WHERE api_key_hash = ? AND user_id = ?)`, apiKeyHash, userID).Scan(&alreadyBound); err != nil {
			return nil, err
		}
		if !alreadyBound {
			if err := checkAPIKeyCapacity(ctx, tx, userID); err != nil {
				return nil, err
			}
		}
		if _, err := s.ensureAPIKeyQuotaTx(ctx, tx, apiKeyHash); err != nil {
			return nil, err
		}
		_, err := tx.ExecContext(ctx, `
   INSERT INTO user_api_keys (api_key_hash, user_id, api_key, description, created_at, updated_at)
   VALUES (?, ?, ?, ?, ?, ?)
   ON CONFLICT(api_key_hash) DO UPDATE SET user_id=excluded.user_id,
    api_key=excluded.api_key, description=excluded.description, updated_at=excluded.updated_at
  `, apiKeyHash, userID, apiKey, description, now, now)
		if err != nil {
			return nil, err
		}
		_, err = tx.ExecContext(ctx, `UPDATE users SET updated_at=? WHERE id=?`, now, userID)
		if err != nil {
			return nil, err
		}
		if status.Exhausted {
			return s.removeRemoteAPIKeyForMutation(ctx, cfg, apiKeyHash)
		}
		return nil, nil
	})
}

func (s *Service) generateUniqueAPIKey(ctx context.Context) (string, error) {
	for i := 0; i < 10; i++ {
		var builder strings.Builder
		builder.WriteString(generatedAPIKeyPrefix)
		for j := 0; j < generatedAPIKeyLength; j++ {
			index, err := rand.Int(rand.Reader, big.NewInt(int64(len(generatedAPIKeyAlphabet))))
			if err != nil {
				return "", err
			}
			builder.WriteByte(generatedAPIKeyAlphabet[index.Int64()])
		}
		apiKey := builder.String()
		var count int
		if err := s.rt.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM user_api_keys WHERE api_key_hash = ?`, core.HashAPIKey(apiKey)).Scan(&count); err != nil {
			return "", err
		}
		if count == 0 {
			return apiKey, nil
		}
	}
	return "", core.ConflictError("生成 API KEY 失败，请重试")
}

const userSelectColumns = `id, username, is_admin, nickname, CAST(disabled_at AS TEXT), password_hash, password_salt,
	CAST(created_at AS TEXT), CAST(updated_at AS TEXT)`

func (s *Service) allUsers(ctx context.Context) ([]core.UserRecord, error) {
	rows, err := s.rt.DB.QueryContext(ctx, `SELECT `+userSelectColumns+` FROM users ORDER BY id`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var users []core.UserRecord
	for rows.Next() {
		user, err := scanUser(rows)
		if err != nil {
			return nil, err
		}
		users = append(users, user)
	}
	return users, rows.Err()
}

type userScanner interface {
	Scan(dest ...any) error
}

func scanUser(scanner userScanner) (core.UserRecord, error) {
	var user core.UserRecord
	var disabledAt, passwordHash, passwordSalt, createdAt, updatedAt sql.NullString
	err := scanner.Scan(
		&user.ID, &user.Username, &user.IsAdmin, &user.Nickname, &disabledAt,
		&passwordHash, &passwordSalt, &createdAt, &updatedAt,
	)
	if err != nil {
		return core.UserRecord{}, err
	}
	user.DisabledAt = core.TimePtr(disabledAt)
	user.PasswordHash = core.NullableString(passwordHash)
	user.PasswordSalt = core.NullableString(passwordSalt)
	if parsed, ok := core.ParseDBTime(createdAt.String); ok {
		user.CreatedAt = parsed
	}
	if parsed, ok := core.ParseDBTime(updatedAt.String); ok {
		user.UpdatedAt = parsed
	}
	return user, nil
}

func (s *Service) getUser(ctx context.Context, id int) (core.UserRecord, error) {
	row := s.rt.DB.QueryRowContext(ctx, `SELECT `+userSelectColumns+` FROM users WHERE id = ?`, id)
	user, err := scanUser(row)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return core.UserRecord{}, core.NotFoundError("用户不存在")
		}
		return core.UserRecord{}, err
	}
	return user, nil
}

func (s *Service) userByUsername(ctx context.Context, username string) (core.UserRecord, error) {
	row := s.rt.DB.QueryRowContext(ctx, `SELECT `+userSelectColumns+` FROM users WHERE username = ?`, username)
	return scanUser(row)
}

func (s *Service) getActiveUser(ctx context.Context, id int) (core.UserRecord, error) {
	user, err := s.getUser(ctx, id)
	if err != nil {
		return core.UserRecord{}, err
	}
	if user.DisabledAt != nil {
		return core.UserRecord{}, core.ConflictError("用户已禁用")
	}
	return user, nil
}

func (s *Service) ensureUsernameAvailable(ctx context.Context, username string, exceptID *int) error {
	var id int
	err := s.rt.DB.QueryRowContext(ctx, `SELECT id FROM users WHERE username = ?`, username).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	if exceptID == nil || id != *exceptID {
		return core.ConflictError("账号已存在")
	}
	return nil
}

func (s *Service) userAPIKeys(ctx context.Context, userID int) ([]UserAPIKey, error) {
	rows, err := s.rt.DB.QueryContext(ctx, `SELECT api_key_hash, user_id, api_key, description, CAST(created_at AS TEXT), CAST(updated_at AS TEXT) FROM user_api_keys WHERE user_id = ? ORDER BY created_at, api_key_hash`, userID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	keys, err := scanAPIKeys(rows)
	rows.Close()
	if err != nil {
		return nil, err
	}
	for i := range keys {
		keys[i].Quota, err = s.apiKeyQuotaStatus(ctx, keys[i].APIKeyHash)
		if err != nil {
			return nil, err
		}
	}
	return keys, nil
}

func (s *Service) getAPIKey(ctx context.Context, apiKeyHash string) (UserAPIKey, error) {
	rows, err := s.rt.DB.QueryContext(ctx, `SELECT api_key_hash, user_id, api_key, description, CAST(created_at AS TEXT), CAST(updated_at AS TEXT) FROM user_api_keys WHERE api_key_hash = ?`, apiKeyHash)
	if err != nil {
		return UserAPIKey{}, err
	}
	defer rows.Close()
	keys, err := scanAPIKeys(rows)
	rows.Close()
	if err != nil {
		return UserAPIKey{}, err
	}
	if len(keys) == 0 {
		return UserAPIKey{}, core.NotFoundError("API KEY 不存在")
	}
	keys[0].Quota, err = s.apiKeyQuotaStatus(ctx, keys[0].APIKeyHash)
	if err != nil {
		return UserAPIKey{}, err
	}
	return keys[0], nil
}

func scanAPIKeys(rows *sql.Rows) ([]UserAPIKey, error) {
	var keys []UserAPIKey
	for rows.Next() {
		var key UserAPIKey
		var apiKey, createdAt, updatedAt sql.NullString
		if err := rows.Scan(&key.APIKeyHash, &key.UserID, &apiKey, &key.Description, &createdAt, &updatedAt); err != nil {
			return nil, err
		}
		key.APIKey = core.NullableString(apiKey)
		key.CreatedAt = core.TimePtr(createdAt)
		key.UpdatedAt = core.TimePtr(updatedAt)
		keys = append(keys, key)
	}
	return keys, rows.Err()
}

func (s *Service) keySummaries(ctx context.Context) ([]UserApiKeySummary, error) {
	rows, err := s.rt.DB.QueryContext(ctx, `
		SELECT k.api_key_hash, k.user_id, k.api_key, k.description, CAST(k.created_at AS TEXT), CAST(k.updated_at AS TEXT),
		       u.nickname, u.username
		FROM user_api_keys k
		LEFT JOIN users u ON u.id = k.user_id
	`)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	var summaries []UserApiKeySummary
	for rows.Next() {
		var summary UserApiKeySummary
		var apiKey, createdAt, updatedAt, nickname, username sql.NullString
		var userID int
		if err := rows.Scan(&summary.APIKeyHash, &userID, &apiKey, &summary.Description, &createdAt, &updatedAt, &nickname, &username); err != nil {
			return nil, err
		}
		summary.APIKey = core.NullableString(apiKey)
		summary.CreatedAt = core.TimePtr(createdAt)
		summary.UpdatedAt = core.TimePtr(updatedAt)
		summary.UserID = &userID
		if username.Valid {
			label := strings.TrimSpace(nickname.String)
			if label == "" {
				label = username.String
			}
			summary.UserName = &label
		}
		summary.Providers = []string{}
		summary.Models = []string{}
		summaries = append(summaries, summary)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	rows.Close()
	for i := range summaries {
		summaries[i].Quota, err = s.apiKeyQuotaStatus(ctx, summaries[i].APIKeyHash)
		if err != nil {
			return nil, err
		}
	}
	sort.Slice(summaries, func(i, j int) bool {
		left, right := time.Time{}, time.Time{}
		if summaries[i].UpdatedAt != nil {
			left = *summaries[i].UpdatedAt
		}
		if summaries[j].UpdatedAt != nil {
			right = *summaries[j].UpdatedAt
		}
		return left.After(right)
	})
	return summaries, nil
}

func (s *Service) keySummaryByHash(ctx context.Context, apiKeyHash string, fullKey *string) (UserApiKeySummary, error) {
	summaries, err := s.keySummaries(ctx)
	if err != nil {
		return UserApiKeySummary{}, err
	}
	for _, summary := range summaries {
		if summary.APIKeyHash == apiKeyHash {
			if fullKey != nil {
				summary.APIKey = fullKey
			}
			return summary, nil
		}
	}
	return UserApiKeySummary{}, core.NotFoundError("API KEY 不存在")
}

type userUsageSummary struct {
	Records               int
	SuccessRecords        int
	FailedRecords         int
	TotalTokens           int
	TodayRecords          int
	TodaySuccessRecords   int
	TodayFailedRecords    int
	TodayInputTokens      int
	TodayOutputTokens     int
	TodayCachedTokens     int
	TodayReasoningTokens  int
	TodayTotalTokens      int
	TodayEstimatedCostUSD float64
	TodayUnpricedRecords  int
	FirstSeenAt           *time.Time
	LastSeenAt            *time.Time
	LastProvider          *string
	LastModel             *string
	Providers             []string
	Models                []string
}

func emptyUserUsageSummary() userUsageSummary {
	return userUsageSummary{Providers: []string{}, Models: []string{}}
}

func (s *Service) userUsageSummaries(ctx context.Context) (map[string]userUsageSummary, error) {
	return s.streamUserUsageSummaries(ctx)
}

func appendUniqueString(items *[]string, seen map[string]bool, value *string) {
	if value == nil {
		return
	}
	normalized := strings.TrimSpace(*value)
	if normalized == "" || seen[normalized] {
		return
	}
	seen[normalized] = true
	*items = append(*items, normalized)
}

func displayUserName(user core.UserRecord) string {
	if strings.TrimSpace(user.Nickname) != "" {
		return strings.TrimSpace(user.Nickname)
	}
	if strings.TrimSpace(user.Username) != "" {
		return strings.TrimSpace(user.Username)
	}
	return "未知用户"
}

func userSummaryResponse(user core.UserRecord, keys []UserApiKeySummary, usage userUsageSummary, plans []core.UserPlanBrief) UserSummaryResponse {
	if usage.Providers == nil {
		usage = emptyUserUsageSummary()
	}
	if plans == nil {
		plans = []core.UserPlanBrief{}
	}
	return UserSummaryResponse{
		ID:                    user.ID,
		Username:              user.Username,
		IsAdmin:               user.IsAdmin,
		Nickname:              user.Nickname,
		DisabledAt:            user.DisabledAt,
		PasswordSet:           user.PasswordHash != nil && user.PasswordSalt != nil,
		CreatedAt:             user.CreatedAt,
		UpdatedAt:             user.UpdatedAt,
		APIKeys:               keys,
		KeyCount:              len(keys),
		Records:               usage.Records,
		SuccessRecords:        usage.SuccessRecords,
		FailedRecords:         usage.FailedRecords,
		TotalTokens:           usage.TotalTokens,
		TodayRecords:          usage.TodayRecords,
		TodaySuccessRecords:   usage.TodaySuccessRecords,
		TodayFailedRecords:    usage.TodayFailedRecords,
		TodayInputTokens:      usage.TodayInputTokens,
		TodayOutputTokens:     usage.TodayOutputTokens,
		TodayCachedTokens:     usage.TodayCachedTokens,
		TodayReasoningTokens:  usage.TodayReasoningTokens,
		TodayTotalTokens:      usage.TodayTotalTokens,
		TodayEstimatedCostUSD: usage.TodayEstimatedCostUSD,
		TodayUnpricedRecords:  usage.TodayUnpricedRecords,
		FirstSeenAt:           usage.FirstSeenAt,
		LastSeenAt:            usage.LastSeenAt,
		LastProvider:          usage.LastProvider,
		LastModel:             usage.LastModel,
		Providers:             usage.Providers,
		Models:                usage.Models,
		Plans:                 plans,
	}
}
