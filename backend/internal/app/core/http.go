package core

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log"
	"net/http"
	"net/url"
	slashpath "path"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"cpa-pool/backend/internal/platform/cpahttp"
	"cpa-pool/backend/internal/security"
)

type AppError struct {
	Code    string
	Message string
	Status  int
}

func (e *AppError) Error() string {
	return e.Message
}

func NewAppError(code string, status int, message string) *AppError {
	return &AppError{Code: code, Status: status, Message: message}
}

func AuthenticationError(message string) *AppError {
	return NewAppError("authentication_failed", http.StatusUnauthorized, message)
}

func ForbiddenError(message string) *AppError {
	return NewAppError("forbidden", http.StatusForbidden, message)
}

func NotFoundError(message string) *AppError {
	return NewAppError("not_found", http.StatusNotFound, message)
}

func ConflictError(message string) *AppError {
	return NewAppError("conflict", http.StatusConflict, message)
}

func ValidationError(message string) *AppError {
	return NewAppError("validation_error", http.StatusUnprocessableEntity, message)
}

func MethodNotAllowed() error {
	return NewAppError("method_not_allowed", http.StatusMethodNotAllowed, "Method Not Allowed")
}

func RequireMethod(r *http.Request, methods ...string) error {
	for _, method := range methods {
		if r.Method == method {
			return nil
		}
	}
	return MethodNotAllowed()
}

type HandlerFunc func(http.ResponseWriter, *http.Request) error

func Wrap(fn HandlerFunc) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		defer func() {
			if recovered := recover(); recovered != nil {
				log.Printf("panic handling %s %s: %v", r.Method, r.URL.Path, recovered)
				WriteAppError(w, NewAppError("app_error", http.StatusInternalServerError, "服务器内部错误"))
			}
		}()
		if err := fn(w, r); err != nil {
			var appErr *AppError
			if errors.As(err, &appErr) {
				WriteAppError(w, appErr)
				return
			}
			log.Printf("request failed %s %s: %v", r.Method, r.URL.Path, err)
			WriteAppError(w, NewAppError("app_error", http.StatusInternalServerError, "服务器内部错误"))
		}
	}
}

func WithCORS(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		origin := r.Header.Get("Origin")
		if origin == "http://127.0.0.1:5173" || origin == "http://localhost:5173" {
			w.Header().Set("Access-Control-Allow-Origin", origin)
			w.Header().Set("Access-Control-Allow-Credentials", "true")
			w.Header().Set("Vary", "Origin")
		}
		w.Header().Set("Access-Control-Allow-Headers", "Content-Type, Authorization, X-Management-Key")
		w.Header().Set("Access-Control-Allow-Methods", "GET, POST, PUT, PATCH, DELETE, OPTIONS")
		if r.Method == http.MethodOptions {
			w.WriteHeader(http.StatusNoContent)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func WriteJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetEscapeHTML(false)
	_ = encoder.Encode(APIJSONValue(value))
}

func WriteNoContent(w http.ResponseWriter) {
	w.WriteHeader(http.StatusNoContent)
}

func WriteAppError(w http.ResponseWriter, err *AppError) {
	if err.Status == 0 {
		err.Status = http.StatusBadRequest
	}
	WriteJSON(w, err.Status, map[string]any{
		"detail": map[string]string{
			"code":    err.Code,
			"message": err.Message,
		},
	})
}

func DecodeJSON(r *http.Request, target any) error {
	defer r.Body.Close()
	decoder := json.NewDecoder(io.LimitReader(r.Body, 4<<20))
	if err := decoder.Decode(target); err != nil {
		return ValidationError("请求体不是有效 JSON")
	}
	return nil
}

func ReadAllAndRestore(r *http.Request) []byte {
	body, _ := io.ReadAll(io.LimitReader(r.Body, 4<<20))
	_ = r.Body.Close()
	r.Body = io.NopCloser(bytes.NewReader(body))
	return body
}

func ParseIntPath(value string) (int, error) {
	id, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || id <= 0 {
		return 0, NotFoundError("资源不存在")
	}
	return id, nil
}

func SplitPath(path, prefix string) []string {
	trimmed := strings.Trim(strings.TrimPrefix(path, prefix), "/")
	if trimmed == "" {
		return nil
	}
	return strings.Split(trimmed, "/")
}

func CleanSPAPath(requestPath string) string {
	cleaned := slashpath.Clean("/" + strings.TrimPrefix(requestPath, "/"))
	if cleaned == "/" {
		return ""
	}
	return strings.TrimPrefix(cleaned, "/")
}

func InsideDir(base, target string) bool {
	baseAbs, err := filepath.Abs(base)
	if err != nil {
		return false
	}
	targetAbs, err := filepath.Abs(target)
	if err != nil {
		return false
	}
	rel, err := filepath.Rel(baseAbs, targetAbs)
	return err == nil && rel != "." && !strings.HasPrefix(rel, ".."+string(filepath.Separator)) && rel != ".."
}

func CreateSalt() (string, error) {
	return security.CreateSalt()
}

func CreateSecret() (string, error) {
	return security.CreateSecret()
}

func HashPassword(password, salt string) string {
	return security.HashPassword(password, salt)
}

func VerifyPassword(password, salt, expected string) bool {
	return security.VerifyPassword(password, salt, expected)
}

func HashAPIKey(apiKey string) string {
	return security.HashAPIKey(apiKey)
}

func MaskSecret(value *string) string {
	return security.MaskSecret(value)
}

func ReadSessionToken(token, secret string) (*security.Identity, bool) {
	return security.ReadSessionToken(token, secret)
}

func SetSessionCookie(w http.ResponseWriter, userID int, secret string) error {
	return security.SetSessionCookie(w, userID, secret)
}

func ClearSessionCookie(w http.ResponseWriter) {
	security.ClearSessionCookie(w)
}

type AuthUser struct {
	ID                 int    `json:"id"`
	Username           string `json:"username"`
	IsAdmin            bool   `json:"is_admin"`
	MustChangePassword bool   `json:"must_change_password"`
}

func (rt *Runtime) CurrentUser(ctx context.Context, r *http.Request) (*AuthUser, error) {
	cookie, err := r.Cookie(security.SessionCookieName())
	if err != nil || strings.TrimSpace(cookie.Value) == "" {
		return nil, AuthenticationError("请先登录")
	}
	var sessionSecret string
	if err := rt.ReadConn().QueryRowContext(ctx, `SELECT session_secret FROM app_settings WHERE id = 1`).Scan(&sessionSecret); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, fmt.Errorf("%w: app_settings id=1 is missing; run `cpa-pool migrate`", ErrAppSettingsMissing)
		}
		return nil, err
	}
	identity, ok := ReadSessionToken(cookie.Value, sessionSecret)
	if !ok {
		return nil, AuthenticationError("登录会话已失效")
	}
	var row *sql.Row
	if identity.UserID != nil {
		row = rt.ReadConn().QueryRowContext(ctx, `SELECT id, username, is_admin FROM users WHERE id = ? AND disabled_at IS NULL`, *identity.UserID)
	} else if identity.Username != nil {
		row = rt.ReadConn().QueryRowContext(ctx, `SELECT id, username, is_admin FROM users WHERE username = ? AND disabled_at IS NULL`, *identity.Username)
	} else {
		return nil, AuthenticationError("登录会话已失效")
	}
	user := AuthUser{}
	if err := row.Scan(&user.ID, &user.Username, &user.IsAdmin); err != nil {
		if errors.Is(err, sql.ErrNoRows) {
			return nil, AuthenticationError("登录会话已失效")
		}
		return nil, err
	}
	return &user, nil
}

func (rt *Runtime) ReadyUser(ctx context.Context, r *http.Request) (*AuthUser, error) {
	user, err := rt.CurrentUser(ctx, r)
	if err != nil {
		return nil, err
	}
	if user.MustChangePassword {
		return nil, ForbiddenError("首次登录后必须先修改账号密码")
	}
	return user, nil
}

func (rt *Runtime) AdminUser(ctx context.Context, r *http.Request) (*AuthUser, error) {
	user, err := rt.ReadyUser(ctx, r)
	if err != nil {
		return nil, err
	}
	if !user.IsAdmin {
		return nil, ForbiddenError("需要管理员权限")
	}
	return user, nil
}

func HTTPClient(timeout time.Duration) *http.Client {
	return cpahttp.Client(timeout)
}

func ManagementHeaders(key string) http.Header {
	return cpahttp.ManagementHeaders(key)
}

func MakeURL(baseURL, path string, query url.Values) string {
	return cpahttp.MakeURL(baseURL, path, query)
}

func DoJSON(ctx context.Context, client *http.Client, method, target string, headers http.Header, body any) (*http.Response, []byte, error) {
	return cpahttp.DoJSON(ctx, client, method, target, headers, body)
}

func EnsureHTTPSURL(sourceURL string) error {
	if err := cpahttp.EnsureHTTPSURL(sourceURL); err != nil {
		return ValidationError("URL 必须是有效的 HTTP/HTTPS 地址")
	}
	return nil
}
