package users

import (
	"context"
	"net/http"

	"cpa-pool/backend/internal/app/auth"
	"cpa-pool/backend/internal/app/core"
	"cpa-pool/backend/internal/app/pricing"
	"cpa-pool/backend/internal/app/usage"
)

type Deps struct {
	Auth    *auth.Service
	Pricing *pricing.Service
	Usage   *usage.Service

	ApplyPlanChargeWithPrices func(ctx context.Context, record core.UsageRecord, cachedPrices *map[[2]string]pricing.ModelPrice) error
	LoadUserPlansBriefMap     func(ctx context.Context) (map[int][]core.UserPlanBrief, error)
}

type Service struct {
	rt   *core.Runtime
	deps Deps
}

func NewService(rt *core.Runtime, deps Deps) *Service {
	return &Service{rt: rt, deps: deps}
}

func NewAPIKeyQuotaRunner(svc *Service) *APIKeyQuotaRunner {
	return &APIKeyQuotaRunner{svc: svc}
}

func (s *Service) HandleUsers(w http.ResponseWriter, r *http.Request) error {
	return s.handleUsers(w, r)
}

func (s *Service) HandleUserByPath(w http.ResponseWriter, r *http.Request) error {
	return s.handleUserByPath(w, r)
}

func (s *Service) HandleCurrentUserAPIKeys(w http.ResponseWriter, r *http.Request) error {
	return s.handleCurrentUserAPIKeys(w, r)
}

func (s *Service) HandleCurrentUserAPIKeyByHash(w http.ResponseWriter, r *http.Request) error {
	return s.handleCurrentUserAPIKeyByHash(w, r)
}

func (s *Service) HandleAvailableModels(w http.ResponseWriter, r *http.Request) error {
	return s.handleAvailableModels(w, r)
}

func (s *Service) AllUsers(ctx context.Context) ([]core.UserRecord, error) {
	return s.allUsers(ctx)
}

func (s *Service) GetUser(ctx context.Context, id int) (core.UserRecord, error) {
	return s.getUser(ctx, id)
}

func (s *Service) UserByUsername(ctx context.Context, username string) (core.UserRecord, error) {
	return s.userByUsername(ctx, username)
}

func (s *Service) GetAPIKey(ctx context.Context, apiKeyHash string) (UserAPIKey, error) {
	return s.getAPIKey(ctx, apiKeyHash)
}

func (s *Service) APIKeyQuotaAvailable(ctx context.Context, apiKeyHash string) (bool, error) {
	return s.apiKeyQuotaAvailable(ctx, apiKeyHash)
}

func (s *Service) StrictUnboundRemoteAPIKeys(ctx context.Context, cfg core.AppConfig) ([]string, error) {
	return s.strictUnboundRemoteAPIKeys(ctx, cfg)
}

func (s *Service) ApplyQuotaChargeWithPrices(ctx context.Context, record core.UsageRecord, cachedPrices *map[[2]string]pricing.ModelPrice) error {
	return s.applyQuotaChargeWithPrices(ctx, record, cachedPrices)
}

func (s *Service) ApplyAPIKeyQuotaChargeWithPrices(ctx context.Context, record core.UsageRecord, cachedPrices *map[[2]string]pricing.ModelPrice) error {
	return s.applyAPIKeyQuotaChargeWithPrices(ctx, record, cachedPrices)
}

func (s *Service) RecoverQuotaCharges(ctx context.Context) error {
	return s.recoverQuotaCharges(ctx)
}

func (s *Service) SyncAPIKeyQuotas(ctx context.Context, onlyID string) error {
	return s.syncAPIKeyQuotas(ctx, onlyID)
}

func (s *Service) SyncAPIKeyQuotasBackground(ctx context.Context) error {
	return s.syncAPIKeyQuotasBackground(ctx)
}

func (s *Service) UserUsageSummaries(ctx context.Context) (map[string]userUsageSummary, error) {
	return s.userUsageSummaries(ctx)
}

func (s *Service) APIKeyQuotaStatus(ctx context.Context, hash string) (APIKeyQuotaStatus, error) {
	return s.apiKeyQuotaStatus(ctx, hash)
}

func (s *Service) UpdateAPIKeyQuota(ctx context.Context, userID int, hash string, limit *float64) (UserApiKeySummary, error) {
	return s.updateAPIKeyQuota(ctx, userID, hash, limit)
}

func (s *Service) CreateAPIKeyForUser(ctx context.Context, userID int, username string, payload APIKeyPayload) (UserApiKeySummary, error) {
	return s.createAPIKeyForUser(ctx, userID, username, payload)
}

func (s *Service) UpdateCurrentUserAPIKey(ctx context.Context, user *core.AuthUser, apiKeyHash string, payload APIKeyPayload) (UserApiKeySummary, error) {
	return s.updateCurrentUserAPIKey(ctx, user, apiKeyHash, payload)
}

func (s *Service) DeleteCurrentUserAPIKey(ctx context.Context, user *core.AuthUser, apiKeyHash string) error {
	return s.deleteCurrentUserAPIKey(ctx, user, apiKeyHash)
}

func (s *Service) BindUserAPIKey(ctx context.Context, userID int, payload UserAPIKeyBindPayload) (UserApiKeySummary, error) {
	return s.bindUserAPIKey(ctx, userID, payload)
}

func (s *Service) DisableUser(ctx context.Context, id int) error {
	return s.disableUser(ctx, id)
}

func (s *Service) EnableUser(ctx context.Context, id int) error {
	return s.enableUser(ctx, id)
}

func (s *Service) AvailableModelsForUser(ctx context.Context, userID int) (core.AvailableModelsResponse, error) {
	return s.availableModelsForUser(ctx, userID)
}

func (s *Service) StreamUserUsageSummaries(ctx context.Context) (map[string]userUsageSummary, error) {
	return s.streamUserUsageSummaries(ctx)
}

func (s *Service) UnboundAPIKeyHistory(ctx context.Context) (map[string]UnboundAPIKeySummary, error) {
	return s.unboundAPIKeyHistory(ctx)
}

func (s *Service) UnboundAPIKeys(ctx context.Context) ([]UnboundAPIKeySummary, error) {
	return s.unboundAPIKeys(ctx)
}

func (s *Service) DeleteUnboundAPIKey(ctx context.Context, hash string) error {
	return s.deleteUnboundAPIKey(ctx, hash)
}

func (s *Service) BindUnboundAPIKey(ctx context.Context, hash string, payload UnboundAPIKeyBindPayload) error {
	return s.bindUnboundAPIKey(ctx, hash, payload)
}

func SameUnboundRemoteKeys(left, right []string) bool {
	return sameUnboundRemoteKeys(left, right)
}

func DisplayUserName(u core.UserRecord) string {
	return displayUserName(u)
}

func FetchAvailableModelItems(ctx context.Context, cfg core.AppConfig, apiKey string) ([]any, error) {
	return fetchAvailableModelItems(ctx, cfg, apiKey)
}

func ParseAvailableModel(raw any, source core.AvailableModelSource) *core.AvailableModelItem {
	return parseAvailableModel(raw, source)
}

func MergeAvailableModel(dst *core.AvailableModelItem, src core.AvailableModelItem) {
	mergeAvailableModel(dst, src)
}

func StringValue(value any) *string {
	return stringValue(value)
}

const (
	GeneratedAPIKeyPrefix = generatedAPIKeyPrefix
	GeneratedAPIKeyLength = generatedAPIKeyLength
)

type (
	UserUsageSummary         = userUsageSummary
	APIKeyPayload            = apiKeyPayload
	UserAPIKeyBindPayload    = userAPIKeyBindPayload
	UnboundAPIKeySummary     = unboundAPIKeySummary
	UnboundAPIKeyBindPayload = unboundAPIKeyBindPayload
)
