package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"strings"
	"time"

	"cpa-pool/backend/internal/app/core"
)

type APIKeyTestInfo struct {
	UserID         int
	APIKey         *string
	QuotaExhausted bool
}

type Deps struct {
	GetAPIKey func(ctx context.Context, apiKeyHash string) (APIKeyTestInfo, error)
}

type Service struct {
	rt   *core.Runtime
	deps Deps
}

func NewService(rt *core.Runtime, deps Deps) *Service {
	return &Service{rt: rt, deps: deps}
}

type loginRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
}

type setupRequest struct {
	Username string `json:"username"`
	Password string `json:"password"`
	Nickname string `json:"nickname"`
}

type changeCredentialsRequest struct {
	Password        string  `json:"password"`
	CurrentPassword *string `json:"current_password"`
}

func (s *Service) HandleAuth(w http.ResponseWriter, r *http.Request) error {
	path := strings.TrimPrefix(r.URL.Path, "/api/auth")
	switch path {
	case "/login":
		if err := core.RequireMethod(r, http.MethodPost); err != nil {
			return err
		}
		return s.handleLogin(w, r)
	case "/setup":
		if r.Method == http.MethodGet {
			return s.handleSetupState(w, r)
		}
		if r.Method == http.MethodPost {
			return s.handleSetupFirstAdmin(w, r)
		}
		return core.MethodNotAllowed()
	case "/me":
		if err := core.RequireMethod(r, http.MethodGet); err != nil {
			return err
		}
		user, err := s.rt.CurrentUser(r.Context(), r)
		if err != nil {
			return err
		}
		core.WriteJSON(w, http.StatusOK, user)
		return nil
	case "/change-credentials":
		if err := core.RequireMethod(r, http.MethodPost); err != nil {
			return err
		}
		return s.handleChangeCredentials(w, r)
	case "/logout":
		if err := core.RequireMethod(r, http.MethodPost); err != nil {
			return err
		}
		core.ClearSessionCookie(w)
		core.WriteJSON(w, http.StatusOK, map[string]bool{"ok": true})
		return nil
	default:
		return core.NotFoundError("Not Found")
	}
}

func (s *Service) handleLogin(w http.ResponseWriter, r *http.Request) error {
	var payload loginRequest
	if err := core.DecodeJSON(r, &payload); err != nil {
		return err
	}
	username := strings.TrimSpace(payload.Username)
	if username == "" || strings.TrimSpace(payload.Password) == "" {
		return core.ValidationError("账号和密码不能为空")
	}
	count, err := s.UserCount(r.Context())
	if err != nil {
		return err
	}
	if count == 0 {
		return core.ConflictError("系统尚未初始化，请先创建第一个管理员账号")
	}
	user, hash, salt, disabled, err := s.userCredentialsByUsername(r.Context(), username)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return core.AuthenticationError("用户名或密码不正确")
		}
		return err
	}
	if disabled || hash == nil || salt == nil || !core.VerifyPassword(payload.Password, *salt, *hash) {
		return core.AuthenticationError("用户名或密码不正确")
	}
	cfg, err := s.rt.LoadConfig(r.Context())
	if err != nil {
		return err
	}
	if err := core.SetSessionCookie(w, user.ID, cfg.SessionSecret); err != nil {
		return err
	}
	core.WriteJSON(w, http.StatusOK, user)
	return nil
}

func (s *Service) handleSetupState(w http.ResponseWriter, r *http.Request) error {
	count, err := s.UserCount(r.Context())
	if err != nil {
		return err
	}
	core.WriteJSON(w, http.StatusOK, map[string]bool{"setup_required": count == 0})
	return nil
}

func (s *Service) handleSetupFirstAdmin(w http.ResponseWriter, r *http.Request) error {
	var payload setupRequest
	if err := core.DecodeJSON(r, &payload); err != nil {
		return err
	}
	username := strings.TrimSpace(payload.Username)
	nickname := strings.TrimSpace(payload.Nickname)
	if username == "" || nickname == "" {
		return core.ValidationError("账号和昵称不能为空")
	}
	if len(payload.Password) < 8 {
		return core.ValidationError("密码长度不能少于 8 位")
	}
	count, err := s.UserCount(r.Context())
	if err != nil {
		return err
	}
	if count > 0 {
		return core.ConflictError("第一个管理员账号已存在")
	}
	salt, err := core.CreateSalt()
	if err != nil {
		return err
	}
	now := core.DBTime(time.Now())
	result, err := s.rt.DB.ExecContext(r.Context(), `
		INSERT INTO users (username, password_hash, password_salt, is_admin, nickname, created_at, updated_at)
		VALUES (?, ?, ?, 1, ?, ?, ?)
	`, username, core.HashPassword(payload.Password, salt), salt, nickname, now, now)
	if err != nil {
		return err
	}
	id, _ := result.LastInsertId()
	cfg, err := s.rt.LoadConfig(r.Context())
	if err != nil {
		return err
	}
	if err := core.SetSessionCookie(w, int(id), cfg.SessionSecret); err != nil {
		return err
	}
	core.WriteJSON(w, http.StatusOK, core.AuthUser{ID: int(id), Username: username, IsAdmin: true})
	return nil
}

func (s *Service) handleChangeCredentials(w http.ResponseWriter, r *http.Request) error {
	current, err := s.rt.CurrentUser(r.Context(), r)
	if err != nil {
		return err
	}
	var payload changeCredentialsRequest
	if err := core.DecodeJSON(r, &payload); err != nil {
		return err
	}
	if len(payload.Password) < 8 {
		return core.ValidationError("密码长度不能少于 8 位")
	}
	if payload.CurrentPassword == nil {
		return core.ForbiddenError("需要提供当前密码")
	}
	var passwordHash, passwordSalt sql.NullString
	err = s.rt.DB.QueryRowContext(r.Context(), `SELECT password_hash, password_salt FROM users WHERE id = ? AND disabled_at IS NULL`, current.ID).Scan(&passwordHash, &passwordSalt)
	if err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return core.AuthenticationError("登录会话已失效")
		}
		return err
	}
	if !passwordHash.Valid || !passwordSalt.Valid || !core.VerifyPassword(*payload.CurrentPassword, passwordSalt.String, passwordHash.String) {
		return core.AuthenticationError("当前密码不正确")
	}
	salt, err := core.CreateSalt()
	if err != nil {
		return err
	}
	_, err = s.rt.DB.ExecContext(r.Context(), `UPDATE users SET password_hash = ?, password_salt = ?, updated_at = ? WHERE id = ?`, core.HashPassword(payload.Password, salt), salt, core.DBTime(time.Now()), current.ID)
	if err != nil {
		return err
	}
	cfg, err := s.rt.LoadConfig(r.Context())
	if err != nil {
		return err
	}
	if err := core.SetSessionCookie(w, current.ID, cfg.SessionSecret); err != nil {
		return err
	}
	core.WriteJSON(w, http.StatusOK, current)
	return nil
}

func (s *Service) UserCount(ctx context.Context) (int, error) {
	var count int
	err := s.rt.DB.QueryRowContext(ctx, `SELECT COUNT(*) FROM users`).Scan(&count)
	return count, err
}

func (s *Service) FirstActiveUserID(ctx context.Context) (*int, error) {
	var id int
	err := s.rt.DB.QueryRowContext(ctx, `SELECT id FROM users WHERE disabled_at IS NULL ORDER BY id LIMIT 1`).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil
	}
	if err != nil {
		return nil, err
	}
	return &id, nil
}

func (s *Service) EnsureUsersInitialized(ctx context.Context) error {
	id, err := s.FirstActiveUserID(ctx)
	if err != nil {
		return err
	}
	if id == nil {
		return core.ConflictError("请先创建第一个管理员账号")
	}
	return nil
}

func (s *Service) userCredentialsByUsername(ctx context.Context, username string) (core.AuthUser, *string, *string, bool, error) {
	var user core.AuthUser
	var passwordHash, passwordSalt, disabledAt sql.NullString
	err := s.rt.DB.QueryRowContext(ctx, `SELECT id, username, is_admin, password_hash, password_salt, disabled_at FROM users WHERE username = ?`, username).Scan(&user.ID, &user.Username, &user.IsAdmin, &passwordHash, &passwordSalt, &disabledAt)
	if err != nil {
		return core.AuthUser{}, nil, nil, false, err
	}
	return user, core.NullableString(passwordHash), core.NullableString(passwordSalt), disabledAt.Valid, nil
}
