package usage

import (
	"context"
	"cpa-pool/backend/internal/app/pricing"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"sort"
	"strconv"
	"strings"
	"time"

	"cpa-pool/backend/internal/app/core"
)

var usageEmailPattern = regexp.MustCompile(`(?i)[a-z0-9._%+\-]+@[a-z0-9.\-]+\.[a-z]{2,}`)

type UsageFilters struct {
	UncoveredOnly     bool // Internal aggregate read: covered details remain available to record queries.
	Scope             string
	Start             *time.Time
	End               *time.Time
	UserID            *int
	UsageUsername     *string
	APIKeyDescription *string
	APIKeyHash        *string
	UnknownUser       bool
	UnknownKey        bool
	Provider          *string
	Model             *string
	SourceKey         *string
	Endpoint          *string
	PlanID            *string
	Failed            *bool
	RequestID         *string
}

func usageAPITime(value time.Time) string {
	return core.APIDateTime(value)
}

func usageAPITimePtr(value *time.Time) *string {
	if value == nil {
		return nil
	}
	formatted := usageAPITime(*value)
	return &formatted
}

type usageAccessScope struct {
	UserID   int
	Username string
	IsAdmin  bool
}

type usageRedactionOptions struct {
	MaskSource    bool
	MaskAuthIndex bool
}

func (s *Service) handleUsage(w http.ResponseWriter, r *http.Request) error {
	user, err := s.rt.ReadyUser(r.Context(), r)
	if err != nil {
		return err
	}
	parts := core.SplitPath(r.URL.Path, "/api/usage/")
	if len(parts) == 0 {
		return core.NotFoundError("Not Found")
	}
	filters, err := parseUsageFilters(r)
	if err != nil {
		return err
	}
	switch parts[0] {
	case "summary":
		if err := core.RequireMethod(r, http.MethodGet); err != nil {
			return err
		}
		return s.usageSummary(w, r, filters, user)
	case "trends":
		if err := core.RequireMethod(r, http.MethodGet); err != nil {
			return err
		}
		return s.usageTrends(w, r, filters, user)
	case "rankings":
		if err := core.RequireMethod(r, http.MethodGet); err != nil {
			return err
		}
		return s.usageRankings(w, r, filters, user)
	case "distributions":
		if err := core.RequireMethod(r, http.MethodGet); err != nil {
			return err
		}
		return s.usageDistributions(w, r, filters, user)
	case "dashboard":
		if err := core.RequireMethod(r, http.MethodGet); err != nil {
			return err
		}
		return s.usageDashboard(w, r, filters, user)
	case "overview":
		if err := core.RequireMethod(r, http.MethodGet); err != nil {
			return err
		}
		return s.usageOverview(w, r, filters, user)
	case "records":
		if err := core.RequireMethod(r, http.MethodGet); err != nil {
			return err
		}
		if len(parts) == 2 {
			id, err := core.ParseIntPath(parts[1])
			if err != nil {
				return err
			}
			return s.usageRecordDetail(w, r, id, user)
		}
		return s.usageRecords(w, r, filters, user)
	case "options":
		if err := core.RequireMethod(r, http.MethodGet); err != nil {
			return err
		}
		return s.usageOptions(w, r, filters, user)
	default:
		return core.NotFoundError("Not Found")
	}
}

func parseUsageFilters(r *http.Request) (UsageFilters, error) {
	query := r.URL.Query()
	filters := UsageFilters{Scope: query.Get("scope")}
	if filters.Scope != "" && filters.Scope != "admin" && filters.Scope != "account" {
		return filters, core.ValidationError("scope 参数无效")
	}
	if value := strings.TrimSpace(query.Get("start")); value != "" {
		parsed, err := parseQueryTime(value)
		if err != nil {
			return filters, core.ValidationError("start 时间格式无效")
		}
		filters.Start = &parsed
	}
	if value := strings.TrimSpace(query.Get("end")); value != "" {
		parsed, err := parseQueryTime(value)
		if err != nil {
			return filters, core.ValidationError("end 时间格式无效")
		}
		filters.End = &parsed
	}
	if value := strings.TrimSpace(query.Get("user_id")); value != "" {
		id, err := strconv.Atoi(value)
		if err != nil {
			return filters, core.ValidationError("user_id 参数无效")
		}
		filters.UserID = &id
	}
	filters.APIKeyDescription = stringPtrFromQuery(query.Get("api_key_description"))
	filters.APIKeyHash = stringPtrFromQuery(query.Get("api_key_hash"))
	if filters.APIKeyHash != nil {
		decoded, err := hex.DecodeString(*filters.APIKeyHash)
		if err != nil || len(decoded) != sha256.Size {
			return filters, core.ValidationError("api_key_hash 参数无效")
		}
		normalized := strings.ToLower(*filters.APIKeyHash)
		filters.APIKeyHash = &normalized
	}
	for name, target := range map[string]*bool{"unknown_user": &filters.UnknownUser, "unknown_key": &filters.UnknownKey} {
		if value := strings.TrimSpace(query.Get(name)); value != "" {
			parsed, err := strconv.ParseBool(value)
			if err != nil {
				return filters, core.ValidationError(name + " 参数无效")
			}
			*target = parsed
		}
	}
	filters.Provider = stringPtrFromQuery(query.Get("provider"))
	filters.Model = stringPtrFromQuery(query.Get("model"))
	filters.SourceKey = stringPtrFromQuery(query.Get("source_key"))
	filters.Endpoint = stringPtrFromQuery(query.Get("endpoint"))
	filters.PlanID = stringPtrFromQuery(query.Get("plan_id"))
	filters.RequestID = stringPtrFromQuery(query.Get("request_id"))
	if value := strings.TrimSpace(query.Get("failed")); value != "" {
		parsed, err := strconv.ParseBool(value)
		if err != nil {
			return filters, core.ValidationError("failed 参数无效")
		}
		filters.Failed = &parsed
	}
	return filters, nil
}

func parseQueryTime(value string) (time.Time, error) {
	if parsed, ok := core.ParseInputTime(value); ok {
		return parsed, nil
	}
	return time.Parse(time.RFC3339, value)
}

func stringPtrFromQuery(value string) *string {
	normalized := strings.TrimSpace(value)
	if normalized == "" {
		return nil
	}
	return &normalized
}

func defaultTodayRange() (time.Time, time.Time) {
	now := time.Now().In(core.TimeLocation)
	start := time.Date(now.Year(), now.Month(), now.Day(), 0, 0, 0, 0, core.TimeLocation)
	return start, start.Add(24 * time.Hour)
}

func normalizedUsageFilters(filters UsageFilters) UsageFilters {
	if filters.Start != nil && filters.End != nil {
		return filters
	}
	start, end := defaultTodayRange()
	if filters.Start == nil {
		filters.Start = &start
	}
	if filters.End == nil {
		filters.End = &end
	}
	return filters
}

func accessScope(user *core.AuthUser, requested string) usageAccessScope {
	accountScoped := requested == "account" || !user.IsAdmin
	return usageAccessScope{
		UserID:   user.ID,
		Username: user.Username,
		IsAdmin:  !accountScoped,
	}
}

func (s *Service) scopedFilters(ctx context.Context, filters UsageFilters, scope usageAccessScope) (UsageFilters, error) {
	if !scope.IsAdmin {
		filters.UsageUsername = &scope.Username
		filters.UserID = &scope.UserID
		filters.SourceKey = nil
		return filters, nil
	}
	if filters.UserID != nil && filters.UsageUsername == nil {
		user, err := s.deps.GetUser(ctx, *filters.UserID)
		if err != nil {
			return filters, nil
		}
		filters.UsageUsername = &user.Username
	}
	return filters, nil
}

func (s *Service) usageSummary(w http.ResponseWriter, r *http.Request, filters UsageFilters, user *core.AuthUser) error {
	scope := accessScope(user, filters.Scope)
	scoped, err := s.scopedFilters(r.Context(), normalizedUsageFilters(filters), scope)
	if err != nil {
		return err
	}
	records, scoped, err := s.statisticsUsageRecordsWithFilters(r.Context(), scoped, "")
	if err != nil {
		return err
	}
	prices, err := s.deps.Pricing.PriceMap(r.Context())
	if err != nil {
		return err
	}
	core.WriteJSON(w, http.StatusOK, usageSummaryFromRecords(scoped, records, prices))
	return nil
}

func (s *Service) usageTrends(w http.ResponseWriter, r *http.Request, filters UsageFilters, user *core.AuthUser) error {
	scope := accessScope(user, filters.Scope)
	scoped, err := s.scopedFilters(r.Context(), normalizedUsageFilters(filters), scope)
	if err != nil {
		return err
	}
	records, scoped, err := s.statisticsUsageRecordsWithFilters(r.Context(), scoped, "timestamp ASC")
	if err != nil {
		return err
	}
	prices, err := s.deps.Pricing.PriceMap(r.Context())
	if err != nil {
		return err
	}
	core.WriteJSON(w, http.StatusOK, trendPointsFromRecords(scoped, records, prices))
	return nil
}

func (s *Service) usageRankings(w http.ResponseWriter, r *http.Request, filters UsageFilters, user *core.AuthUser) error {
	groupBy := r.URL.Query().Get("group_by")
	if groupBy == "" || groupBy == "api_key" {
		groupBy = "api_key_description"
	}
	if groupBy != "api_key_description" && groupBy != "model" && groupBy != "user" {
		return core.ValidationError("group_by 参数无效")
	}
	scope := accessScope(user, filters.Scope)
	if !scope.IsAdmin && groupBy == "user" {
		core.WriteJSON(w, http.StatusOK, map[string]any{"group_by": "user", "items": []any{}})
		return nil
	}
	scoped, err := s.scopedFilters(r.Context(), filters, scope)
	if err != nil {
		return err
	}
	records, scoped, err := s.statisticsUsageRecordsWithFilters(r.Context(), scoped, "")
	if err != nil {
		return err
	}
	prices, err := s.deps.Pricing.PriceMap(r.Context())
	if err != nil {
		return err
	}
	users, err := s.userLookup(r.Context(), scope)
	if err != nil {
		return err
	}
	core.WriteJSON(w, http.StatusOK, rankingFromRecords(records, prices, groupBy, users))
	return nil
}

func (s *Service) usageDistributions(w http.ResponseWriter, r *http.Request, filters UsageFilters, user *core.AuthUser) error {
	scope := accessScope(user, filters.Scope)
	scoped, err := s.scopedFilters(r.Context(), filters, scope)
	if err != nil {
		return err
	}
	records, scoped, err := s.statisticsUsageRecordsWithFilters(r.Context(), scoped, "")
	if err != nil {
		return err
	}
	prices, err := s.deps.Pricing.PriceMap(r.Context())
	if err != nil {
		return err
	}
	core.WriteJSON(w, http.StatusOK, distributionsFromRecords(records, prices))
	return nil
}

func (s *Service) usageOverview(w http.ResponseWriter, r *http.Request, filters UsageFilters, user *core.AuthUser) error {
	scope := accessScope(user, filters.Scope)
	scoped, err := s.scopedFilters(r.Context(), normalizedUsageFilters(filters), scope)
	if err != nil {
		return err
	}
	records, scoped, err := s.statisticsUsageRecordsWithFilters(r.Context(), scoped, "timestamp ASC")
	if err != nil {
		return err
	}
	prices, err := s.deps.Pricing.PriceMap(r.Context())
	if err != nil {
		return err
	}
	users, err := s.userLookup(r.Context(), scope)
	if err != nil {
		return err
	}
	options, err := s.usageOptionsResponse(r.Context(), user, usageOptionFilters(filters))
	if err != nil {
		return err
	}
	result := usageOverviewFromRecords(scoped, records, prices, users, scope.IsAdmin)
	result["options"] = options
	core.WriteJSON(w, http.StatusOK, result)
	return nil
}

func usageOverviewFromRecords(filters UsageFilters, records []core.UsageRecord, prices map[[2]string]pricing.ModelPrice, users map[string]userInfo, admin bool) map[string]any {
	apiKeys := rankingFromRecords(records, prices, "api_key_description", users)
	userRanking := map[string]any{"group_by": "user", "items": []any{}}
	if admin {
		userRanking = rankingFromRecords(records, prices, "user", users)
	}
	return map[string]any{
		"summary":                     usageSummaryFromRecords(filters, records, prices),
		"trends":                      trendPointsFromRecords(filters, records, prices),
		"user_ranking":                userRanking,
		"api_key_description_ranking": apiKeys,
		"api_key_ranking":             apiKeys,
		"model_ranking":               rankingFromRecords(records, prices, "model", users),
		"distributions":               distributionsFromRecords(records, prices),
	}
}

func (s *Service) usageRecords(w http.ResponseWriter, r *http.Request, filters UsageFilters, user *core.AuthUser) error {
	scope := accessScope(user, filters.Scope)
	if s.checkUsageETag(r.Context(), w, r, "records", user, scope, false) {
		return nil
	}
	scoped, err := s.scopedFilters(r.Context(), normalizedUsageFilters(filters), scope)
	if err != nil {
		return err
	}
	page := parsePositiveInt(r.URL.Query().Get("page"), 1)
	pageSize := parsePositiveInt(r.URL.Query().Get("page_size"), 50)
	if pageSize > 200 {
		pageSize = 200
	}
	if err := core.RLockUsage(r.Context(), &s.rt.UsageMu); err != nil {
		return err
	}
	records, err := s.pagedUsageRecords(r.Context(), scoped, page, pageSize)
	if err != nil {
		s.rt.UsageMu.RUnlock()
		return err
	}
	prices, err := s.deps.Pricing.PriceMap(r.Context())
	if err != nil {
		s.rt.UsageMu.RUnlock()
		return err
	}
	summary, total, err := s.filteredUsageSummaryWithDetailCount(r.Context(), scoped, prices)
	s.rt.UsageMu.RUnlock()
	if err != nil {
		return err
	}
	users, err := s.userLookup(r.Context(), scope)
	if err != nil {
		return err
	}
	planNames, err := s.usagePlanNames(r.Context(), records)
	if err != nil {
		return err
	}
	items := make([]map[string]any, 0, len(records))
	redaction := usageRedactionOptions{MaskSource: !scope.IsAdmin, MaskAuthIndex: !scope.IsAdmin}
	aliases := s.deps.Credentials.UsageAliases(r.Context(), records, scope.IsAdmin)
	for _, record := range records {
		item := listItemFromRecord(record, users, prices, redaction)
		if name, ok := planNames[record.PlanID]; ok {
			item["plan_name"] = name
		}
		if alias, ok := aliases[record.ID]; ok {
			item["source_alias"] = alias
		}
		items = append(items, item)
	}
	core.WriteJSON(w, http.StatusOK, map[string]any{
		"items":     items,
		"summary":   summary,
		"total":     total,
		"page":      page,
		"page_size": pageSize,
		"start":     usageAPITimePtr(scoped.Start),
		"end":       usageAPITimePtr(scoped.End),
	})
	return nil
}

func (s *Service) usageRecordDetail(w http.ResponseWriter, r *http.Request, recordID int, user *core.AuthUser) error {
	scope := accessScope(user, r.URL.Query().Get("scope"))
	record, err := s.getUsageRecordWithPayload(r.Context(), recordID)
	if err != nil {
		return err
	}
	if !scope.IsAdmin && (record.UsageUsername == nil || *record.UsageUsername != scope.Username) {
		return core.NotFoundError("usage 记录不存在")
	}
	users, err := s.userLookup(r.Context(), scope)
	if err != nil {
		return err
	}
	prices, err := s.deps.Pricing.PriceMap(r.Context())
	if err != nil {
		return err
	}
	redaction := usageRedactionOptions{MaskSource: !scope.IsAdmin, MaskAuthIndex: !scope.IsAdmin}
	item := listItemFromRecord(record, users, prices, redaction)
	item["raw_json"] = redactedRawJSON(record.RawJSON, usageRecordAuth(record), redaction)
	core.WriteJSON(w, http.StatusOK, item)
	return nil
}

func (s *Service) usageOptions(w http.ResponseWriter, r *http.Request, filters UsageFilters, user *core.AuthUser) error {
	response, err := s.usageOptionsResponse(r.Context(), user, usageOptionFilters(filters))
	if err != nil {
		return err
	}
	core.WriteJSON(w, http.StatusOK, response)
	return nil
}

func usageOptionFilters(filters UsageFilters) UsageFilters {
	return normalizedUsageFilters(UsageFilters{
		Scope: filters.Scope,
		Start: filters.Start,
		End:   filters.End,
	})
}

func (s *Service) usageOptionsResponse(ctx context.Context, user *core.AuthUser, filters UsageFilters) (map[string]any, error) {
	scope := accessScope(user, filters.Scope)
	scoped, err := s.scopedFilters(ctx, filters, scope)
	if err != nil {
		return nil, err
	}

	usernameSet := map[string]bool{}
	providerSet := map[string]bool{}
	modelSet := map[string]bool{}
	endpointSet := map[string]bool{}
	descSet := map[string]bool{}
	planIDSet := map[string]bool{}
	type sourceOption struct {
		Key   string
		Label string
	}
	sourceMap := map[string]sourceOption{}

	addNonEmpty := func(set map[string]bool, value sql.NullString) {
		if value.Valid && strings.TrimSpace(value.String) != "" {
			set[value.String] = true
		}
	}

	readOptions := func() error {
		if err := core.RLockUsage(ctx, &s.rt.UsageMu); err != nil {
			return err
		}
		defer s.rt.UsageMu.RUnlock()
		normalized, err := s.normalizeSnapshotFilters(ctx, scoped)
		if err != nil {
			return err
		}
		useSnapshots := normalized.SourceKey == nil && normalized.RequestID == nil
		rawFilters := normalized
		rawFilters.UncoveredOnly = useSnapshots
		where, args := usageWhere(rawFilters)

		// Distinct scan over uncovered usage_records only (today / un-snapshotted rows)
		// via ix_usage_records_snapshot_pending when snapshots cover historical days.
		if scope.IsAdmin {
			rows, err := s.rt.ReadConn().QueryContext(ctx, `SELECT DISTINCT usage_username, provider, model, endpoint, api_key_description, plan_id, source, auth, auth_type FROM usage_records `+where, args...)
			if err != nil {
				return err
			}
			for rows.Next() {
				var username, provider, model, endpoint, desc, planID, source, auth, authType sql.NullString
				if err := rows.Scan(&username, &provider, &model, &endpoint, &desc, &planID, &source, &auth, &authType); err != nil {
					rows.Close()
					return err
				}
				addNonEmpty(usernameSet, username)
				addNonEmpty(providerSet, provider)
				addNonEmpty(modelSet, model)
				addNonEmpty(endpointSet, endpoint)
				addNonEmpty(descSet, desc)
				addNonEmpty(planIDSet, planID)
				if source.Valid {
					sourceValue := strings.TrimSpace(source.String)
					if sourceValue != "" {
						var resolvedAuth *string
						if authType.Valid && strings.TrimSpace(authType.String) != "" {
							v := strings.TrimSpace(authType.String)
							resolvedAuth = &v
						} else if auth.Valid {
							resolvedAuth = &auth.String
						}
						displaySource := redactedUsageSource(&sourceValue, resolvedAuth, usageRedactionOptions{})
						sourceKey := usageSourceKey(&sourceValue)
						if displaySource != nil && sourceKey != nil {
							existing, ok := sourceMap[*sourceKey]
							if !ok || (existing.Label == sourceValue && *displaySource != sourceValue) {
								sourceMap[*sourceKey] = sourceOption{Key: *sourceKey, Label: *displaySource}
							}
						}
					}
				}
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return err
			}
			rows.Close()
		} else {
			rows, err := s.rt.ReadConn().QueryContext(ctx, `SELECT DISTINCT provider, model, endpoint, api_key_description, plan_id FROM usage_records `+where, args...)
			if err != nil {
				return err
			}
			for rows.Next() {
				var provider, model, endpoint, desc, planID sql.NullString
				if err := rows.Scan(&provider, &model, &endpoint, &desc, &planID); err != nil {
					rows.Close()
					return err
				}
				addNonEmpty(providerSet, provider)
				addNonEmpty(modelSet, model)
				addNonEmpty(endpointSet, endpoint)
				addNonEmpty(descSet, desc)
				addNonEmpty(planIDSet, planID)
			}
			if err := rows.Err(); err != nil {
				rows.Close()
				return err
			}
			rows.Close()
		}

		// Single distinct scan over columnar usage_snapshots for historical days.
		if useSnapshots {
			snapWhere, snapArgs := snapshotWhere(normalized)
			if scope.IsAdmin {
				snapRows, err := s.rt.ReadConn().QueryContext(ctx, `SELECT DISTINCT usage_username, provider, model, endpoint, api_key_description, plan_id FROM usage_snapshots `+snapWhere+` AND requests > 0`, snapArgs...)
				if err != nil {
					return err
				}
				for snapRows.Next() {
					var username, provider, model, endpoint, desc, planID sql.NullString
					if err := snapRows.Scan(&username, &provider, &model, &endpoint, &desc, &planID); err != nil {
						snapRows.Close()
						return err
					}
					addNonEmpty(usernameSet, username)
					addNonEmpty(providerSet, provider)
					addNonEmpty(modelSet, model)
					addNonEmpty(endpointSet, endpoint)
					addNonEmpty(descSet, desc)
					addNonEmpty(planIDSet, planID)
				}
				if err := snapRows.Err(); err != nil {
					snapRows.Close()
					return err
				}
				snapRows.Close()
			} else {
				snapRows, err := s.rt.ReadConn().QueryContext(ctx, `SELECT DISTINCT provider, model, endpoint, api_key_description, plan_id FROM usage_snapshots `+snapWhere+` AND requests > 0`, snapArgs...)
				if err != nil {
					return err
				}
				for snapRows.Next() {
					var provider, model, endpoint, desc, planID sql.NullString
					if err := snapRows.Scan(&provider, &model, &endpoint, &desc, &planID); err != nil {
						snapRows.Close()
						return err
					}
					addNonEmpty(providerSet, provider)
					addNonEmpty(modelSet, model)
					addNonEmpty(endpointSet, endpoint)
					addNonEmpty(descSet, desc)
					addNonEmpty(planIDSet, planID)
				}
				if err := snapRows.Err(); err != nil {
					snapRows.Close()
					return err
				}
				snapRows.Close()
			}
		}
		return nil
	}
	if err := readOptions(); err != nil {
		return nil, err
	}

	sortedKeys := func(set map[string]bool) []string {
		out := make([]string, 0, len(set))
		for k := range set {
			out = append(out, k)
		}
		sort.Strings(out)
		return out
	}

	users := []map[string]any{}
	if scope.IsAdmin {
		usernames := sortedKeys(usernameSet)
		userLookup, err := s.userLookup(ctx, scope)
		if err != nil {
			return nil, err
		}
		for _, username := range usernames {
			if info, ok := userLookup[username]; ok {
				id := info.ID
				users = append(users, rankingItem(strconv.Itoa(id), info.Name, 0, 0, 0, 0, &id, nil))
			}
		}
	}
	providers := sortedKeys(providerSet)
	models := sortedKeys(modelSet)
	endpoints := sortedKeys(endpointSet)
	descriptions := sortedKeys(descSet)
	planIDs := sortedKeys(planIDSet)

	sources := make([]map[string]string, 0, len(sourceMap))
	if scope.IsAdmin && len(sourceMap) > 0 {
		options := make([]sourceOption, 0, len(sourceMap))
		for _, option := range sourceMap {
			options = append(options, option)
		}
		sort.Slice(options, func(i, j int) bool {
			if options[i].Label == options[j].Label {
				return options[i].Key < options[j].Key
			}
			return options[i].Label < options[j].Label
		})
		for _, option := range options {
			sources = append(sources, map[string]string{
				"key":   option.Key,
				"label": option.Label,
			})
		}
	}

	descriptionItems := make([]map[string]any, 0, len(descriptions))
	for _, description := range descriptions {
		value := description
		descriptionItems = append(descriptionItems, rankingItem(value, value, 0, 0, 0, 0, nil, &value))
	}
	return map[string]any{
		"users":                users,
		"api_key_descriptions": descriptionItems,
		"providers":            providers,
		"plan_ids":             planIDs,
		"models":               models,
		"sources":              sources,
		"endpoints":            endpoints,
	}, nil
}

func parsePositiveInt(value string, fallback int) int {
	parsed, err := strconv.Atoi(strings.TrimSpace(value))
	if err != nil || parsed < 1 {
		return fallback
	}
	return parsed
}

// statisticsUsageRecords combines request details with weighted daily snapshots.
// The shared lock keeps an archive transaction from moving records between reads.
func (s *Service) statisticsUsageRecords(ctx context.Context, filters UsageFilters, orderBy string) ([]core.UsageRecord, error) {
	records, _, err := s.statisticsUsageRecordsWithFilters(ctx, filters, orderBy)
	return records, err
}

func (s *Service) statisticsUsageRecordsWithFilters(ctx context.Context, filters UsageFilters, orderBy string) ([]core.UsageRecord, UsageFilters, error) {
	s.rt.UsageMu.RLock()
	defer s.rt.UsageMu.RUnlock()
	filters, err := s.normalizeSnapshotFilters(ctx, filters)
	if err != nil {
		return nil, filters, err
	}
	filters.UncoveredOnly = filters.SourceKey == nil && filters.RequestID == nil
	records, err := s.queryUsageRecords(ctx, filters, orderBy)
	if err != nil {
		return nil, filters, err
	}
	snapshots, err := s.snapshotUsageRecords(ctx, filters)
	if err != nil {
		return nil, filters, err
	}
	records = append(records, snapshots...)
	descending := strings.Contains(strings.ToUpper(orderBy), "DESC")
	sort.SliceStable(records, func(i, j int) bool {
		if descending {
			return records[i].Timestamp.After(records[j].Timestamp)
		}
		return records[i].Timestamp.Before(records[j].Timestamp)
	})
	return records, filters, nil
}

func usageRecordCount(record core.UsageRecord) int {
	if record.Snapshot {
		return record.RecordCount
	}
	return 1
}

func usageRecordUnpricedCount(record core.UsageRecord, unpriced bool) int {
	if record.Snapshot {
		return record.UnpricedCount
	}
	if unpriced {
		return 1
	}
	return 0
}

func usageRecordSelectSQL() string {
	return `SELECT id, CAST(timestamp AS TEXT), usage_username, api_key_description, provider, model, reasoning_effort, endpoint, source,
 source_account, request_id, auth, auth_index, latency_ms, ttft_ms, failed, input_tokens, output_tokens, cached_tokens,
 cache_read_tokens, cache_creation_tokens, reasoning_tokens, total_tokens, dedupe_key, api_key_hash, plan_id,
 service_tier, auth_type, requested_model, resolved_model, response_model, fail_status_code, fail_summary FROM usage_records`
}

func (s *Service) filteredUsageRecords(ctx context.Context, filters UsageFilters, orderBy string) ([]core.UsageRecord, error) {
	return s.queryUsageRecords(ctx, filters, orderBy)
}

func (s *Service) queryUsageRecords(ctx context.Context, filters UsageFilters, orderBy string) ([]core.UsageRecord, error) {
	where, args := usageWhere(filters)
	query := usageRecordSelectSQL() + " " + where
	if strings.TrimSpace(orderBy) != "" {
		query += " ORDER BY " + orderBy
	} else {
		query += " ORDER BY timestamp"
	}
	rows, err := s.rt.ReadConn().QueryContext(ctx, query, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	records, err := scanUsageRecords(rows)
	if err != nil {
		return nil, err
	}
	return applyUsagePostFilters(records, filters), nil
}

func (s *Service) pagedUsageRecords(ctx context.Context, filters UsageFilters, page, pageSize int) ([]core.UsageRecord, error) {
	if hasUsagePostFilters(filters) {
		records, err := s.filteredUsageRecords(ctx, filters, "timestamp DESC, id DESC")
		if err != nil {
			return nil, err
		}
		start := (page - 1) * pageSize
		if start >= len(records) {
			return []core.UsageRecord{}, nil
		}
		end := start + pageSize
		if end > len(records) {
			end = len(records)
		}
		return records[start:end], nil
	}
	where, args := usageWhere(filters)
	args = append(args, pageSize, (page-1)*pageSize)
	rows, err := s.rt.ReadConn().QueryContext(ctx, usageRecordSelectSQL()+` `+where+` ORDER BY timestamp DESC, id DESC LIMIT ? OFFSET ?`, args...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	return scanUsageRecords(rows)
}

func hasUsagePostFilters(filters UsageFilters) bool {
	return filters.SourceKey != nil
}

func applyUsagePostFilters(records []core.UsageRecord, filters UsageFilters) []core.UsageRecord {
	if !hasUsagePostFilters(filters) {
		return records
	}
	filtered := records[:0]
	for _, record := range records {
		if filters.SourceKey != nil {
			key := usageSourceKey(record.Source)
			if key == nil || *key != *filters.SourceKey {
				continue
			}
		}
		filtered = append(filtered, record)
	}
	return filtered
}

func (s *Service) getUsageRecord(ctx context.Context, id int) (core.UsageRecord, error) {
	rows, err := s.rt.DB.QueryContext(ctx, usageRecordSelectSQL()+` WHERE id = ?`, id)
	if err != nil {
		return core.UsageRecord{}, err
	}
	defer rows.Close()
	records, err := scanUsageRecords(rows)
	if err != nil {
		return core.UsageRecord{}, err
	}
	if len(records) == 0 {
		return core.UsageRecord{}, core.NotFoundError("usage 记录不存在")
	}
	return records[0], nil
}

func (s *Service) getUsageRecordWithPayload(ctx context.Context, id int) (core.UsageRecord, error) {
	rows, err := s.rt.ReadConn().QueryContext(ctx, usageRecordSelectSQL()+` WHERE id = ?`, id)
	if err != nil {
		return core.UsageRecord{}, err
	}
	records, err := scanUsageRecords(rows)
	rows.Close()
	if err != nil {
		return core.UsageRecord{}, err
	}
	if len(records) == 0 {
		return core.UsageRecord{}, core.NotFoundError("usage 记录不存在")
	}
	record := records[0]
	var raw sql.NullString
	if err := s.rt.ReadConn().QueryRowContext(ctx, `SELECT raw_json FROM usage_record_payloads WHERE usage_record_id = ?`, id).Scan(&raw); err == nil && raw.Valid {
		record.RawJSON = raw.String
	} else {
		record.RawJSON = "{}"
	}
	return record, nil
}

func usageWhere(filters UsageFilters) (string, []any) {
	clauses := []string{"1 = 1"}
	if filters.UncoveredOnly {
		clauses = append(clauses, "snapshot_covered=0")
	}
	args := []any{}
	if filters.Start != nil {
		clauses = append(clauses, "timestamp >= ?")
		args = append(args, core.DBTime(*filters.Start))
	}
	if filters.End != nil {
		clauses = append(clauses, "timestamp < ?")
		args = append(args, core.DBTime(*filters.End))
	}
	if filters.UsageUsername != nil {
		clauses = append(clauses, "usage_username = ?")
		args = append(args, *filters.UsageUsername)
	}
	if filters.UnknownUser {
		clauses = append(clauses, "TRIM(COALESCE(usage_username, '')) IN ('', '未绑定')")
	}
	if filters.UnknownKey {
		clauses = append(clauses, "TRIM(COALESCE(api_key_description, '')) IN ('', '未绑定')")
	}
	if filters.APIKeyHash != nil {
		clauses = append(clauses, "api_key_hash = ?")
		args = append(args, *filters.APIKeyHash)
	}
	if filters.APIKeyDescription != nil {
		clauses = append(clauses, "api_key_description = ?")
		args = append(args, *filters.APIKeyDescription)
	}
	if filters.Provider != nil {
		clauses = append(clauses, "provider = ?")
		args = append(args, *filters.Provider)
	}
	if filters.Model != nil {
		clauses = append(clauses, "model = ?")
		args = append(args, *filters.Model)
	}
	if filters.Endpoint != nil {
		clauses = append(clauses, "endpoint = ?")
		args = append(args, *filters.Endpoint)
	}
	if filters.PlanID != nil {
		clauses = append(clauses, "plan_id = ?")
		args = append(args, *filters.PlanID)
	}
	if filters.Failed != nil {
		clauses = append(clauses, "failed = ?")
		args = append(args, *filters.Failed)
	}
	if filters.RequestID != nil {
		clauses = append(clauses, "request_id LIKE ?")
		args = append(args, "%"+*filters.RequestID+"%")
	}
	return "WHERE " + strings.Join(clauses, " AND "), args
}

func scanUsageRecords(rows *sql.Rows) ([]core.UsageRecord, error) {
	var records []core.UsageRecord
	for rows.Next() {
		var record core.UsageRecord
		var timestamp, usageUsername, description, provider, model, reasoningEffort, endpoint, source, sourceAccount, requestID, auth, authIndex sql.NullString
		var serviceTier, authType, requestedModel, resolvedModel, responseModel, failSummary sql.NullString
		var failStatusCode sql.NullInt64
		var latencyFloat, ttftFloat sql.NullFloat64
		if err := rows.Scan(
			&record.ID, &timestamp, &usageUsername, &description, &provider, &model, &reasoningEffort, &endpoint, &source,
			&sourceAccount, &requestID, &auth, &authIndex, &latencyFloat, &ttftFloat, &record.Failed,
			&record.InputTokens, &record.OutputTokens, &record.CachedTokens, &record.CacheReadTokens,
			&record.CacheCreationTokens, &record.ReasoningTokens, &record.TotalTokens, &record.DedupeKey, &record.KeyHash, &record.PlanID,
			&serviceTier, &authType, &requestedModel, &resolvedModel, &responseModel, &failStatusCode, &failSummary,
		); err != nil {
			return nil, err
		}
		if parsed, ok := core.ParseDBTime(timestamp.String); ok {
			record.Timestamp = parsed
		}
		record.UsageUsername = core.NullableString(usageUsername)
		record.APIKeyDescription = core.NullableString(description)
		record.Provider = core.NullableString(provider)
		record.Model = core.NullableString(model)
		record.ReasoningEffort = core.NullableString(reasoningEffort)
		record.Endpoint = core.NullableString(endpoint)
		record.Source = core.NullableString(source)
		record.SourceAccount = core.NullableString(sourceAccount)
		record.RequestID = core.NullableString(requestID)
		record.Auth = core.NullableString(auth)
		record.AuthIndex = core.NullableString(authIndex)
		record.LatencyMS = core.NullableFloat(latencyFloat)
		record.TTFTMS = core.NullableFloat(ttftFloat)
		if serviceTier.Valid && strings.TrimSpace(serviceTier.String) != "" {
			v := strings.ToLower(strings.TrimSpace(serviceTier.String))
			record.ServiceTier = &v
		}
		if authType.Valid && strings.TrimSpace(authType.String) != "" {
			v := strings.TrimSpace(authType.String)
			record.AuthType = &v
		}
		record.RequestedModel = core.NullableString(requestedModel)
		record.ResolvedModel = core.NullableString(resolvedModel)
		record.ResponseModel = core.NullableString(responseModel)
		record.FailStatusCode = core.NullableInt(failStatusCode)
		record.FailSummary = core.NullableString(failSummary)
		records = append(records, record)
	}
	return records, rows.Err()
}

type userInfo struct {
	ID       int
	Username string
	Name     string
}

func (s *Service) userLookup(ctx context.Context, scope usageAccessScope) (map[string]userInfo, error) {
	if !scope.IsAdmin {
		return map[string]userInfo{
			scope.Username: {ID: scope.UserID, Username: scope.Username, Name: scope.Username},
		}, nil
	}
	users, err := s.deps.AllUsers(ctx)
	if err != nil {
		return nil, err
	}
	lookup := map[string]userInfo{}
	for _, user := range users {
		name := s.deps.DisplayUserName(user)
		if user.DisabledAt != nil {
			name += " (已禁用)"
		}
		lookup[user.Username] = userInfo{ID: user.ID, Username: user.Username, Name: name}
	}
	return lookup, nil
}

func (s *Service) usagePlanNames(ctx context.Context, records []core.UsageRecord) (map[string]string, error) {
	names := make(map[string]string)
	ids := make([]any, 0, len(records))
	seen := make(map[string]bool)
	for _, record := range records {
		if record.PlanID != "" && !seen[record.PlanID] {
			seen[record.PlanID] = true
			ids = append(ids, record.PlanID)
		}
	}
	if len(ids) == 0 {
		return names, nil
	}
	query := "SELECT plan_id, name FROM plans WHERE plan_id IN (?" + strings.Repeat(",?", len(ids)-1) + ")"
	rows, err := s.rt.ReadConn().QueryContext(ctx, query, ids...)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	for rows.Next() {
		var id, name string
		if err := rows.Scan(&id, &name); err != nil {
			return nil, err
		}
		names[id] = name
	}
	return names, rows.Err()
}

func listItemFromRecord(record core.UsageRecord, users map[string]userInfo, prices map[[2]string]pricing.ModelPrice, redaction usageRedactionOptions) map[string]any {
	amount, unpriced := pricing.RecordCost(record, prices)
	userID := (*int)(nil)
	userLabel := "未绑定"
	if record.UsageUsername != nil {
		if info, ok := users[*record.UsageUsername]; ok {
			id := info.ID
			userID = &id
			userLabel = info.Name
		} else {
			userLabel = *record.UsageUsername
		}
	}
	authIndex := record.AuthIndex
	if authIndex == nil {
		authIndex = core.RawJSONStringField(record.RawJSON, "auth_index")
	}
	authIndex = redactedAuthIndex(authIndex, redaction)
	auth := usageRecordAuth(record)
	item := map[string]any{
		"id":                    record.ID,
		"plan_id":               stringPtrNonEmpty(record.PlanID),
		"timestamp":             usageAPITime(record.Timestamp),
		"api_key_description":   record.APIKeyDescription,
		"user_id":               userID,
		"user_label":            userLabel,
		"provider":              record.Provider,
		"model":                 record.Model,
		"reasoning_effort":      record.ReasoningEffort,
		"service_tier":          record.ServiceTier,
		"pricing_mode":          pricing.RecordPricingMode(record, prices),
		"endpoint":              record.Endpoint,
		"source":                redactedUsageSource(record.Source, auth, redaction),
		"request_id":            record.RequestID,
		"auth_index":            authIndex,
		"auth":                  auth,
		"latency_ms":            record.LatencyMS,
		"ttft_ms":               record.TTFTMS,
		"failed":                record.Failed,
		"input_tokens":          record.InputTokens,
		"output_tokens":         record.OutputTokens,
		"cached_tokens":         record.CachedTokens,
		"cache_read_tokens":     record.CacheReadTokens,
		"cache_creation_tokens": record.CacheCreationTokens,
		"reasoning_tokens":      record.ReasoningTokens,
		"total_tokens":          record.TotalTokens,
		"estimated_cost_usd":    amount,
		"unpriced":              unpriced,
	}
	for key, value := range usagePresentationFields(record, redaction) {
		item[key] = value
	}
	return item
}

func usageSummaryFromRecords(filters UsageFilters, records []core.UsageRecord, prices map[[2]string]pricing.ModelPrice) map[string]any {
	var summary usageSummaryAccumulator
	for _, record := range records {
		summary.add(record, prices)
	}
	return summary.response(filters)
}

func averageTTFTMS(total float64, count int) *float64 {
	if count == 0 {
		return nil
	}
	average := core.MathRound(total/float64(count), 2)
	return &average
}

func trendPointsFromRecords(filters UsageFilters, records []core.UsageRecord, prices map[[2]string]pricing.ModelPrice) []map[string]any {
	buckets := map[string][]core.UsageRecord{}
	duration := 24 * time.Hour
	if filters.Start != nil && filters.End != nil {
		duration = filters.End.Sub(*filters.Start)
	}
	hasSnapshots := false
	for _, record := range records {
		if record.Snapshot {
			hasSnapshots = true
			break
		}
	}
	for _, record := range records {
		timestamp := record.Timestamp.In(core.TimeLocation)
		bucket := timestamp.Format("2006-01-02")
		if duration <= 48*time.Hour && !hasSnapshots {
			bucket = timestamp.Format("2006-01-02 15:00")
		}
		buckets[bucket] = append(buckets[bucket], record)
	}
	keys := make([]string, 0, len(buckets))
	for key := range buckets {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	points := make([]map[string]any, 0, len(keys))
	for _, key := range keys {
		group := buckets[key]
		failed, tokens, count, cost := 0, 0, 0, 0.0
		for _, record := range group {
			count += usageRecordCount(record)
			if record.Failed {
				failed += usageRecordCount(record)
			}
			tokens += pricing.UsageAggregateTotalTokens(record)
			amount, _ := pricing.RecordCost(record, prices)
			cost = core.MathRound(cost+amount, 8)
		}
		points = append(points, map[string]any{
			"bucket":             key,
			"records":            count,
			"failed_records":     failed,
			"total_tokens":       tokens,
			"estimated_cost_usd": cost,
		})
	}
	return points
}

func rankingFromRecords(records []core.UsageRecord, prices map[[2]string]pricing.ModelPrice, groupBy string, users map[string]userInfo) map[string]any {
	return orderedRankingFromRecords(records, prices, groupBy, users, false)
}

func costRankingFromRecords(records []core.UsageRecord, prices map[[2]string]pricing.ModelPrice, groupBy string, users map[string]userInfo) map[string]any {
	return orderedRankingFromRecords(records, prices, groupBy, users, true)
}

func orderedRankingFromRecords(records []core.UsageRecord, prices map[[2]string]pricing.ModelPrice, groupBy string, users map[string]userInfo, byCost bool) map[string]any {
	grouped := map[string][]core.UsageRecord{}
	labels := map[string]string{}
	userIDs := map[string]*int{}
	descriptions := map[string]*string{}
	for _, record := range records {
		key := ""
		label := ""
		switch groupBy {
		case "model":
			provider := core.ValueOr(record.Provider, "unknown")
			model := core.ValueOr(record.Model, "unknown")
			key = provider + "::" + model
			label = provider + " / " + model
		case "user":
			if record.UsageUsername == nil {
				continue
			}
			info, ok := users[*record.UsageUsername]
			if !ok {
				key = *record.UsageUsername
				label = *record.UsageUsername
			} else {
				key = strconv.Itoa(info.ID)
				label = info.Name
				id := info.ID
				userIDs[key] = &id
			}
		default:
			description := ""
			if record.APIKeyDescription != nil {
				description = strings.TrimSpace(*record.APIKeyDescription)
			}
			key = description
			if key == "" {
				key = "unlabeled"
				label = "未设置 KEY 描述"
			} else {
				label = description
				value := description
				descriptions[key] = &value
			}
		}
		grouped[key] = append(grouped[key], record)
		labels[key] = label
	}
	items := make([]map[string]any, 0, len(grouped))
	for key, group := range grouped {
		failed, tokens, count, cost := 0, 0, 0, 0.0
		for _, record := range group {
			count += usageRecordCount(record)
			if record.Failed {
				failed += usageRecordCount(record)
			}
			tokens += pricing.UsageAggregateTotalTokens(record)
			amount, _ := pricing.RecordCost(record, prices)
			cost = core.MathRound(cost+amount, 8)
		}
		items = append(items, rankingItem(key, labels[key], count, failed, tokens, cost, userIDs[key], descriptions[key]))
	}
	sort.Slice(items, func(i, j int) bool {
		if byCost {
			leftCost, rightCost := items[i]["estimated_cost_usd"].(float64), items[j]["estimated_cost_usd"].(float64)
			if leftCost != rightCost {
				return leftCost > rightCost
			}
		}
		leftTokens := items[i]["total_tokens"].(int)
		rightTokens := items[j]["total_tokens"].(int)
		if leftTokens == rightTokens {
			return items[i]["records"].(int) > items[j]["records"].(int)
		}
		return leftTokens > rightTokens
	})
	if len(items) > 20 {
		items = items[:20]
	}
	return map[string]any{"group_by": groupBy, "items": items}
}

func rankingItem(key, label string, records, failed, tokens int, cost float64, userID *int, description *string) map[string]any {
	return map[string]any{
		"key":                 key,
		"label":               label,
		"records":             records,
		"failed_records":      failed,
		"total_tokens":        tokens,
		"estimated_cost_usd":  cost,
		"user_id":             userID,
		"api_key_description": description,
	}
}

func distributionsFromRecords(records []core.UsageRecord, prices map[[2]string]pricing.ModelPrice) map[string]any {
	return map[string]any{
		"providers": distributionItems(records, prices, func(record core.UsageRecord) string { return core.ValueOr(record.Provider, "unknown") }),
		"models":    distributionItems(records, prices, func(record core.UsageRecord) string { return core.ValueOr(record.Model, "unknown") }),
		"endpoints": distributionItems(records, prices, func(record core.UsageRecord) string { return core.ValueOr(record.Endpoint, "unknown") }),
	}
}

func distributionItems(records []core.UsageRecord, prices map[[2]string]pricing.ModelPrice, keyFn func(core.UsageRecord) string) []map[string]any {
	grouped := map[string][]core.UsageRecord{}
	for _, record := range records {
		key := keyFn(record)
		grouped[key] = append(grouped[key], record)
	}
	items := make([]map[string]any, 0, len(grouped))
	for key, group := range grouped {
		tokens, count, cost := 0, 0, 0.0
		for _, record := range group {
			count += usageRecordCount(record)
			tokens += pricing.UsageAggregateTotalTokens(record)
			amount, _ := pricing.RecordCost(record, prices)
			cost = core.MathRound(cost+amount, 8)
		}
		items = append(items, map[string]any{
			"key":                key,
			"label":              key,
			"records":            count,
			"total_tokens":       tokens,
			"estimated_cost_usd": cost,
		})
	}
	sort.Slice(items, func(i, j int) bool { return items[i]["records"].(int) > items[j]["records"].(int) })
	if len(items) > 20 {
		items = items[:20]
	}
	return items
}

func sourceAccountFromUsageSource(source *string) *string {
	if source == nil {
		return nil
	}
	if match := usageEmailPattern.FindString(*source); match != "" {
		normalized := strings.ToLower(strings.TrimSpace(match))
		return &normalized
	}
	return nil
}

func authIndexFromUsagePayload(parsed any) *string {
	return toString(findFirst(parsed, "auth_index", "authIndex", "index", "auth_name", "authName", "account_id", "accountId"))
}

func usageRecordAuth(record core.UsageRecord) *string {
	if record.AuthType != nil && strings.TrimSpace(*record.AuthType) != "" {
		return record.AuthType
	}
	if record.RawJSON != "" {
		if auth := core.RawJSONStringField(record.RawJSON, "auth_type"); auth != nil {
			return auth
		}
	}
	return record.Auth
}

func redactedUsageSource(source *string, authType *string, redaction usageRedactionOptions) *string {
	if source == nil {
		return nil
	}
	if !redaction.MaskSource && !isAPIKeyAuth(authType) {
		return source
	}
	masked := core.MaskSecret(source)
	return &masked
}

func usageSourceKey(source *string) *string {
	if source == nil {
		return nil
	}
	normalized := strings.TrimSpace(*source)
	if normalized == "" {
		return nil
	}
	sum := sha256.Sum256([]byte(normalized))
	key := hex.EncodeToString(sum[:])
	return &key
}

func redactedAuthIndex(authIndex *string, redaction usageRedactionOptions) *string {
	if authIndex == nil || !redaction.MaskAuthIndex {
		return authIndex
	}
	masked := core.MaskSecret(authIndex)
	return &masked
}

func isAPIKeyAuth(authType *string) bool {
	if authType == nil {
		return false
	}
	normalized := strings.ToLower(strings.TrimSpace(*authType))
	normalized = strings.ReplaceAll(normalized, "-", "")
	normalized = strings.ReplaceAll(normalized, "_", "")
	return normalized == "apikey"
}

func redactedRawJSON(rawJSON string, authType *string, redaction usageRedactionOptions) any {
	var payload any
	if err := json.Unmarshal([]byte(rawJSON), &payload); err != nil {
		value := rawJSON
		return core.MaskSecret(&value)
	}
	return redactJSON(payload, authType, redaction)
}

func redactJSON(value any, inheritedAuthType *string, redaction usageRedactionOptions) any {
	switch typed := value.(type) {
	case map[string]any:
		result := map[string]any{}
		authType := jsonStringField(typed, "auth_type")
		if authType == nil {
			authType = jsonStringField(typed, "authType")
		}
		if authType == nil {
			authType = jsonStringField(typed, "auth")
		}
		if authType == nil {
			authType = inheritedAuthType
		}
		for key, child := range typed {
			if shouldRedactJSONField(key, authType, redaction) {
				if child == nil {
					result[key] = nil
				} else {
					text := fmt.Sprint(child)
					result[key] = core.MaskSecret(&text)
				}
			} else {
				result[key] = redactJSON(child, authType, redaction)
			}
		}
		return result
	case []any:
		result := make([]any, 0, len(typed))
		for _, child := range typed {
			result = append(result, redactJSON(child, inheritedAuthType, redaction))
		}
		return result
	default:
		return value
	}
}

func jsonStringField(payload map[string]any, fieldName string) *string {
	value, ok := payload[fieldName]
	if !ok || value == nil {
		return nil
	}
	text := strings.TrimSpace(fmt.Sprint(value))
	if text == "" {
		return nil
	}
	return &text
}

func shouldRedactJSONField(key string, authType *string, redaction usageRedactionOptions) bool {
	lower := strings.ToLower(key)
	if (redaction.MaskSource || isAPIKeyAuth(authType)) && lower == "source" {
		return true
	}
	if redaction.MaskAuthIndex && (lower == "auth_index" || lower == "authindex") {
		return true
	}
	return strings.Contains(lower, "api_key") ||
		strings.Contains(lower, "apikey") ||
		strings.Contains(lower, "authorization") ||
		strings.Contains(lower, "bearer") ||
		strings.Contains(lower, "cookie") ||
		strings.Contains(lower, "key") ||
		strings.Contains(lower, "password") ||
		strings.Contains(lower, "secret") ||
		strings.Contains(lower, "token")
}

func (s *Service) loadPriceMapOnce(ctx context.Context, cache *map[[2]string]pricing.ModelPrice) (map[[2]string]pricing.ModelPrice, error) {
	if cache != nil && *cache != nil {
		return *cache, nil
	}
	prices, err := s.deps.Pricing.PriceMap(ctx)
	if err != nil {
		return nil, err
	}
	if cache != nil {
		*cache = prices
	}
	return prices, nil
}

func (s *Service) saveUsageMessage(ctx context.Context, raw []byte) (core.UsageRecord, bool, error) {
	var prices map[[2]string]pricing.ModelPrice
	return s.saveUsageMessageWithPrices(ctx, raw, &prices)
}

func (s *Service) saveUsageMessageWithPrices(ctx context.Context, raw []byte, cachedPrices *map[[2]string]pricing.ModelPrice) (core.UsageRecord, bool, error) {
	if err := core.LockUsage(ctx, &s.rt.UsageMu); err != nil {
		return core.UsageRecord{}, false, err
	}
	defer s.rt.UsageMu.Unlock()
	normalized, err := normalizeUsage(raw)
	if err != nil {
		return core.UsageRecord{}, false, err
	}
	var archived bool
	if err := s.rt.DB.QueryRowContext(ctx, `SELECT EXISTS(SELECT 1 FROM usage_archive_dedup WHERE dedupe_key = ?)`, normalized.DedupeKey).Scan(&archived); err != nil {
		return core.UsageRecord{}, false, err
	}
	if archived {
		return core.UsageRecord{}, false, nil
	}
	usageUsername, description, err := s.usageOwnerSnapshot(ctx, normalized.APIKeyHash)
	if err != nil {
		return core.UsageRecord{}, false, err
	}
	nowTime := time.Now().In(core.TimeLocation)
	now := core.DBTime(nowTime)
	tx, err := s.rt.DB.BeginTx(ctx, nil)
	if err != nil {
		return core.UsageRecord{}, false, err
	}
	result, err := tx.ExecContext(ctx, `
		INSERT INTO usage_records (
			created_at, timestamp, usage_username, api_key_description, provider, model, endpoint,
			reasoning_effort, source, source_account, request_id, auth, auth_index, latency_ms, ttft_ms, failed, input_tokens, output_tokens,
			cached_tokens, cache_read_tokens, cache_creation_tokens, reasoning_tokens, total_tokens, dedupe_key, api_key_hash,
			quota_settled, service_tier, auth_type, requested_model, resolved_model, response_model, fail_status_code, fail_summary
		) VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, 0, ?, ?, ?, ?, ?, ?, ?)
	`, now, core.DBTime(normalized.Timestamp), usageUsername, description, normalized.Provider, normalized.Model, normalized.Endpoint, normalized.ReasoningEffort, normalized.Source, normalized.SourceAccount, normalized.RequestID, normalized.Auth, normalized.AuthIndex, normalized.LatencyMS, normalized.TTFTMS, normalized.Failed, normalized.InputTokens, normalized.OutputTokens, normalized.CachedTokens, normalized.CacheReadTokens, normalized.CacheCreationTokens, normalized.ReasoningTokens, normalized.TotalTokens, normalized.DedupeKey, normalized.APIKeyHash, normalized.ServiceTier, normalized.AuthType, normalized.RequestedModel, normalized.ResolvedModel, normalized.ResponseModel, normalized.FailStatusCode, normalized.FailSummary)
	if err != nil {
		_ = tx.Rollback()
		if strings.Contains(strings.ToLower(err.Error()), "unique") {
			record, getErr := s.usageRecordByDedupe(ctx, normalized.DedupeKey)
			if getErr != nil {
				return record, false, getErr
			}
			if getErr = s.deps.ApplyAPIKeyQuotaChargeWithPrices(ctx, record, cachedPrices); getErr != nil {
				return record, false, getErr
			}
			getErr = s.deps.ApplyQuotaChargeWithPrices(ctx, record, cachedPrices)
			if getErr == nil {
				_, _ = s.rt.DB.ExecContext(ctx, `UPDATE usage_records SET quota_settled = 1 WHERE id = ?`, record.ID)
				getErr = s.snapshotLateUsage(ctx, record, nowTime)
			}
			return record, false, getErr
		}
		return core.UsageRecord{}, false, err
	}
	id, _ := result.LastInsertId()
	if _, err := tx.ExecContext(ctx, `INSERT INTO usage_record_payloads (usage_record_id, raw_json) VALUES (?, ?)`, id, normalized.RawJSON); err != nil {
		_ = tx.Rollback()
		return core.UsageRecord{}, false, err
	}
	if err := tx.Commit(); err != nil {
		return core.UsageRecord{}, false, err
	}
	s.rt.BumpUsageRev()
	record := core.UsageRecord{
		ID:                  int(id),
		Timestamp:           normalized.Timestamp,
		UsageUsername:       usageUsername,
		APIKeyDescription:   description,
		KeyHash:             normalized.APIKeyHash,
		Provider:            normalized.Provider,
		Model:               normalized.Model,
		Endpoint:            normalized.Endpoint,
		ReasoningEffort:     normalized.ReasoningEffort,
		Source:              normalized.Source,
		SourceAccount:       normalized.SourceAccount,
		RequestID:           normalized.RequestID,
		Auth:                normalized.Auth,
		AuthIndex:           normalized.AuthIndex,
		LatencyMS:           normalized.LatencyMS,
		TTFTMS:              normalized.TTFTMS,
		Failed:              normalized.Failed,
		InputTokens:         normalized.InputTokens,
		OutputTokens:        normalized.OutputTokens,
		CachedTokens:        normalized.CachedTokens,
		CacheReadTokens:     normalized.CacheReadTokens,
		CacheCreationTokens: normalized.CacheCreationTokens,
		ReasoningTokens:     normalized.ReasoningTokens,
		TotalTokens:         normalized.TotalTokens,
		DedupeKey:           normalized.DedupeKey,
		RawJSON:             normalized.RawJSON,
		ServiceTier:         stringPtrNonEmpty(normalized.ServiceTier),
		AuthType:            stringPtrNonEmpty(normalized.AuthType),
		RequestedModel:      normalized.RequestedModel,
		ResolvedModel:       normalized.ResolvedModel,
		ResponseModel:       normalized.ResponseModel,
		FailStatusCode:      normalized.FailStatusCode,
		FailSummary:         normalized.FailSummary,
	}
	if err := s.deps.ApplyAPIKeyQuotaChargeWithPrices(ctx, record, cachedPrices); err != nil {
		return record, false, err
	}
	if err := s.deps.SettleUsageAfterInsertWithPrices(ctx, record, cachedPrices); err != nil {
		return record, false, err
	}
	var settledPlanID string
	if err := s.rt.DB.QueryRowContext(ctx, `SELECT plan_id FROM usage_records WHERE id = ?`, record.ID).Scan(&settledPlanID); err == nil {
		record.PlanID = strings.TrimSpace(settledPlanID)
	}
	if err := s.snapshotLateUsage(ctx, record, nowTime); err != nil {
		return record, false, err
	}
	return record, true, nil
}

func (s *Service) usageRecordByDedupe(ctx context.Context, dedupeKey string) (core.UsageRecord, error) {
	rows, err := s.rt.DB.QueryContext(ctx, usageRecordSelectSQL()+` WHERE dedupe_key = ?`, dedupeKey)
	if err != nil {
		return core.UsageRecord{}, err
	}
	defer rows.Close()
	records, err := scanUsageRecords(rows)
	if err != nil {
		return core.UsageRecord{}, err
	}
	if len(records) == 0 {
		return core.UsageRecord{}, core.NotFoundError("usage 记录不存在")
	}
	return records[0], nil
}

type normalizedUsage struct {
	Timestamp           time.Time
	APIKeyHash          string
	Provider            *string
	Model               *string
	Endpoint            *string
	Source              *string
	SourceAccount       *string
	RequestID           *string
	Auth                *string
	AuthIndex           *string
	LatencyMS           *float64
	ReasoningEffort     *string
	TTFTMS              *float64
	Failed              bool
	InputTokens         int
	OutputTokens        int
	CachedTokens        int
	CacheReadTokens     int
	CacheCreationTokens int
	ReasoningTokens     int
	TotalTokens         int
	DedupeKey           string
	RawJSON             string
	ServiceTier         string
	AuthType            string
	RequestedModel      *string
	ResolvedModel       *string
	ResponseModel       *string
	FailStatusCode      *int
	FailSummary         *string
}

func normalizeUsage(raw []byte) (normalizedUsage, error) {
	var parsed any
	if err := json.Unmarshal(raw, &parsed); err != nil {
		return normalizedUsage{}, errors.New("usage event must be a valid JSON object")
	}
	object, ok := parsed.(map[string]any)
	if !ok {
		return normalizedUsage{}, errors.New("usage event must be a valid JSON object")
	}
	timestampValue, milliseconds := usageTimestampValue(parsed)
	timestamp, err := parseUsageTimestamp(timestampValue, milliseconds)
	if err != nil {
		return normalizedUsage{}, err
	}
	var dedupeKey, rawJSONStr string
	if executionID, ok := object["execution_id"].(string); ok && strings.TrimSpace(executionID) != "" {
		identity := sha256.Sum256([]byte(strings.TrimSpace(executionID)))
		dedupeKey = "cpa:execution:" + hex.EncodeToString(identity[:])
		rawJSONStr = strings.TrimSpace(string(raw))
	} else {
		canonical, err := json.Marshal(parsed)
		if err != nil {
			return normalizedUsage{}, err
		}
		sum := sha256.Sum256(canonical)
		dedupeKey = "raw:" + hex.EncodeToString(sum[:])
		rawJSONStr = string(canonical)
	}
	apiKey := toString(findFirst(parsed, "api_key", "apiKey", "apikey", "key"))
	if apiKey == nil {
		unknown := "unknown"
		apiKey = &unknown
	}
	input := usageToken(parsed, "input_tokens", "prompt_tokens", "promptTokens", "input")
	output := usageToken(parsed, "output_tokens", "completion_tokens", "completionTokens", "output")
	cached := usageToken(parsed, "cached_tokens", "cached_input_tokens", "cached")
	cacheRead := usageToken(parsed, "cache_read_tokens", "cache_read_input_tokens")
	cacheCreation := usageToken(parsed, "cache_creation_tokens", "cache_creation_input_tokens")
	reasoning := usageToken(parsed, "reasoning_tokens", "reasoning")
	total := usageToken(parsed, "total_tokens", "totalTokens", "total")
	if total == 0 {
		total = input + output
		if total == 0 {
			total = cached + reasoning
		}
	}
	source := toString(findFirst(parsed, "source", "origin"))
	provider := toString(findFirst(parsed, "provider", "provider_name"))
	rawMeta := extractUsageRawMetadata(object, core.ValueOr(provider, ""))
	return normalizedUsage{
		Timestamp:           timestamp,
		APIKeyHash:          core.HashAPIKey(*apiKey),
		Provider:            provider,
		Model:               toString(findFirst(parsed, "model", "model_name")),
		Endpoint:            toString(findFirst(parsed, "endpoint", "path", "route")),
		Source:              source,
		SourceAccount:       sourceAccountFromUsageSource(source),
		RequestID:           toString(findFirst(parsed, "request_id", "requestId", "id")),
		Auth:                authLabel(parsed),
		AuthIndex:           authIndexFromUsagePayload(parsed),
		LatencyMS:           toFloat(findFirst(parsed, "latency_ms", "latency", "duration_ms", "duration")),
		ReasoningEffort:     toString(findFirst(parsed, "reasoning_effort", "reasoningEffort")),
		TTFTMS:              toPositiveFloat(findFirst(parsed, "ttft_ms", "ttftMs")),
		Failed:              isUsageFailed(parsed),
		InputTokens:         input,
		OutputTokens:        output,
		CachedTokens:        cached,
		CacheReadTokens:     cacheRead,
		CacheCreationTokens: cacheCreation,
		ReasoningTokens:     reasoning,
		TotalTokens:         total,
		DedupeKey:           dedupeKey,
		RawJSON:             rawJSONStr,
		ServiceTier:         rawMeta.ServiceTier,
		AuthType:            rawMeta.AuthType,
		RequestedModel:      rawMeta.RequestedModel,
		ResolvedModel:       rawMeta.ResolvedModel,
		ResponseModel:       rawMeta.ResponseModel,
		FailStatusCode:      rawMeta.FailStatusCode,
		FailSummary:         rawMeta.FailSummary,
	}, nil
}

func usageToken(value any, keys ...string) int {
	if root, ok := value.(map[string]any); ok {
		if tokens, ok := root["tokens"].(map[string]any); ok {
			for _, key := range keys {
				if token, exists := tokens[key]; exists {
					switch token.(type) {
					case float64, string, bool:
						return toInt(token)
					}
				}
			}
		}
	}
	return toInt(findFirst(value, keys...))
}

func (s *Service) usageOwnerSnapshot(ctx context.Context, apiKeyHash string) (*string, *string, error) {
	var userID int
	var description sql.NullString
	err := s.rt.DB.QueryRowContext(ctx, `SELECT k.user_id,k.description FROM user_api_keys k WHERE k.api_key_hash=?
 UNION ALL SELECT k.user_id,k.description FROM api_key_quota_hashes old
 JOIN api_key_quota_hashes current ON current.quota_id=old.quota_id
 JOIN user_api_keys k ON k.api_key_hash=current.api_key_hash
 WHERE old.api_key_hash=? LIMIT 1`, apiKeyHash, apiKeyHash).Scan(&userID, &description)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, nil, nil
	}
	if err != nil {
		return nil, nil, err
	}
	var username string
	err = s.rt.DB.QueryRowContext(ctx, `SELECT username FROM users WHERE id = ?`, userID).Scan(&username)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, core.NullableString(description), nil
	}
	if err != nil {
		return nil, nil, err
	}
	return &username, core.NullableString(description), nil
}

func findFirst(value any, keys ...string) any {
	keySet := map[string]bool{}
	for _, key := range keys {
		keySet[strings.ToLower(key)] = true
	}
	var walk func(any) any
	walk = func(current any) any {
		switch typed := current.(type) {
		case map[string]any:
			for _, key := range keys {
				if value, ok := typed[key]; ok {
					return value
				}
			}
			for key, child := range typed {
				if keySet[strings.ToLower(key)] {
					return child
				}
				if found := walk(child); found != nil {
					return found
				}
			}
		case []any:
			for _, child := range typed {
				if found := walk(child); found != nil {
					return found
				}
			}
		}
		return nil
	}
	return walk(value)
}

func toString(value any) *string {
	switch typed := value.(type) {
	case string:
		normalized := strings.TrimSpace(typed)
		if normalized == "" {
			return nil
		}
		return &normalized
	case float64:
		text := strconv.FormatFloat(typed, 'f', -1, 64)
		return &text
	case bool:
		text := strconv.FormatBool(typed)
		return &text
	default:
		return nil
	}
}

func toFloat(value any) *float64 {
	switch typed := value.(type) {
	case float64:
		return &typed
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		if err == nil {
			return &parsed
		}
	}
	return nil
}

func toPositiveFloat(value any) *float64 {
	parsed := toFloat(value)
	if parsed == nil || *parsed <= 0 {
		return nil
	}
	return parsed
}

func toInt(value any) int {
	switch typed := value.(type) {
	case float64:
		if typed < 0 {
			return 0
		}
		return int(typed)
	case string:
		parsed, err := strconv.ParseFloat(strings.TrimSpace(typed), 64)
		if err == nil && parsed > 0 {
			return int(parsed)
		}
	case bool:
		if typed {
			return 1
		}
	}
	return 0
}

func authLabel(value any) *string {
	if authType := toString(findFirst(value, "auth_type")); authType != nil {
		return authType
	}
	return toString(findFirst(value, "auth", "authentication"))
}

func isUsageFailed(value any) bool {
	failed := findFirst(value, "failed", "is_failed", "error")
	switch typed := failed.(type) {
	case bool:
		return typed
	case string:
		normalized := strings.ToLower(strings.TrimSpace(typed))
		return normalized == "true" || normalized == "1" || normalized == "yes" || normalized == "failed" || normalized == "error"
	default:
		if failed != nil {
			return true
		}
	}
	success := findFirst(value, "success", "ok")
	if typed, ok := success.(bool); ok {
		return !typed
	}
	status := toInt(findFirst(value, "status", "status_code", "statusCode"))
	return status >= 400
}
