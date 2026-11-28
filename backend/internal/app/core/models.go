package core

import (
	"strings"
	"time"
)

type UsageComputedCost struct {
	Amount   float64
	Unpriced bool
}

type UsageRecord struct {
	StatisticCost *UsageComputedCost `json:"-"`
	ServiceTier   *string
	AuthType      *string

	RequestedModel *string
	ResolvedModel  *string
	ResponseModel  *string
	FailStatusCode *int
	FailSummary    *string
	QuotaSettled   bool

	KeyHash             string
	RecordCount         int
	FrozenCostUSD       *float64
	UnpricedCount       int
	TTFTSamples         int
	Snapshot            bool
	SnapshotFirstAt     *time.Time
	SnapshotLastAt      *time.Time
	ID                  int
	Timestamp           time.Time
	UsageUsername       *string
	APIKeyDescription   *string
	Provider            *string
	Model               *string
	ReasoningEffort     *string
	Endpoint            *string
	Source              *string
	SourceAccount       *string
	RequestID           *string
	Auth                *string
	AuthIndex           *string
	LatencyMS           *float64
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
}

type AvailableModelSource struct {
	APIKeyHash    string `json:"api_key_hash"`
	APIKeyPreview string `json:"api_key_preview"`
	Description   string `json:"description"`
	UserID        *int   `json:"user_id,omitempty"`
	UserLabel     string `json:"user_label,omitempty"`
}

type AvailableModelPrice struct {
	Provider                   string  `json:"provider"`
	Model                      string  `json:"model"`
	InputUSDPerMillion         float64 `json:"input_usd_per_million"`
	OutputUSDPerMillion        float64 `json:"output_usd_per_million"`
	CacheReadUSDPerMillion     float64 `json:"cache_read_usd_per_million"`
	CacheCreationUSDPerMillion float64 `json:"cache_creation_usd_per_million"`
	BillingUnit                string  `json:"billing_unit"`
}

type AvailableModelItem struct {
	ID       string                 `json:"id"`
	Name     string                 `json:"name"`
	Object   *string                `json:"object"`
	Owner    *string                `json:"owner"`
	Created  *int                   `json:"created"`
	Metadata map[string]any         `json:"metadata"`
	Price    *AvailableModelPrice   `json:"price"`
	Sources  []AvailableModelSource `json:"sources"`
}

type AvailableModelKeyError struct {
	APIKeyHash    string `json:"api_key_hash"`
	APIKeyPreview string `json:"api_key_preview"`
	Description   string `json:"description"`
	Message       string `json:"message"`
}

type AvailableModelsResponse struct {
	HasAPIKeys           bool                     `json:"has_api_keys"`
	APIKeyCount          int                      `json:"api_key_count"`
	QueryableAPIKeyCount int                      `json:"queryable_api_key_count"`
	Models               []AvailableModelItem     `json:"models"`
	Errors               []AvailableModelKeyError `json:"errors"`
}

type UserRecord struct {
	ID                   int
	Username             string
	IsAdmin              bool
	Nickname             string
	DisabledAt           *time.Time
	PasswordHash         *string
	PasswordSalt         *string
	CreatedAt            time.Time
	UpdatedAt            time.Time
	QuotaLifetimeUSD     *float64
	QuotaMonthlyUSD      *float64
	QuotaStartedAt       *time.Time
	QuotaMonth           string
	QuotaMonthUsedUSD    float64
	QuotaPausedAt        *time.Time
	QuotaPauseReason     *string
	QuotaSyncError       *string
	QuotaUnpricedRecords int
}

func ValueOr(value *string, fallback string) string {
	if value == nil || strings.TrimSpace(*value) == "" {
		return fallback
	}
	return *value
}
