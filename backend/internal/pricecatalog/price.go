package pricecatalog

import (
	"errors"
	"fmt"
	"math"
	"sort"
	"strings"
)

type ModelPrice struct {
	Prompt                  float64                 `json:"prompt"`
	Completion              float64                 `json:"completion"`
	Cache                   float64                 `json:"cache"`
	CacheRead               float64                 `json:"cacheRead,omitempty"`
	CacheCreation           float64                 `json:"cacheCreation,omitempty"`
	PromptConfigured        bool                    `json:"promptConfigured,omitempty"`
	CompletionConfigured    bool                    `json:"completionConfigured,omitempty"`
	CacheReadConfigured     bool                    `json:"cacheReadConfigured,omitempty"`
	CacheCreationConfigured bool                    `json:"cacheCreationConfigured,omitempty"`
	Source                  string                  `json:"source,omitempty"`
	SourceModelID           string                  `json:"sourceModelId,omitempty"`
	RawJSON                 string                  `json:"rawJson,omitempty"`
	ContextTiers            []ModelPriceContextTier `json:"contextTiers,omitempty"`
	ServiceTiers            []ModelPriceServiceTier `json:"serviceTiers,omitempty"`
	UpdatedAtMS             int64                   `json:"updatedAtMs,omitempty"`
	SyncedAtMS              *int64                  `json:"syncedAtMs,omitempty"`
}

// ModelPriceContextTier is a context-size price override. A request selects
// the highest threshold for which normalized input tokens are strictly greater
// than ThresholdTokens. Configured flags distinguish a missing override from
// an explicit zero price.
type ModelPriceContextTier struct {
	ThresholdTokens         int64   `json:"thresholdTokens"`
	Prompt                  float64 `json:"prompt"`
	Completion              float64 `json:"completion"`
	Cache                   float64 `json:"cache"`
	CacheRead               float64 `json:"cacheRead,omitempty"`
	CacheCreation           float64 `json:"cacheCreation,omitempty"`
	PromptConfigured        bool    `json:"promptConfigured,omitempty"`
	CompletionConfigured    bool    `json:"completionConfigured,omitempty"`
	CacheConfigured         bool    `json:"cacheConfigured,omitempty"`
	CacheReadConfigured     bool    `json:"cacheReadConfigured,omitempty"`
	CacheCreationConfigured bool    `json:"cacheCreationConfigured,omitempty"`
}

// ModelPriceServiceTier is a complete or partial price override for a
// provider mode and its emitted service tier. Mode matches source-side names
// such as "fast", while ServiceTier matches usage values such as "priority".
// Configured flags distinguish missing overrides from explicit zero prices.
type ModelPriceServiceTier struct {
	Mode                    string  `json:"mode"`
	ServiceTier             string  `json:"serviceTier"`
	Prompt                  float64 `json:"prompt"`
	Completion              float64 `json:"completion"`
	Cache                   float64 `json:"cache"`
	CacheRead               float64 `json:"cacheRead,omitempty"`
	CacheCreation           float64 `json:"cacheCreation,omitempty"`
	PromptConfigured        bool    `json:"promptConfigured,omitempty"`
	CompletionConfigured    bool    `json:"completionConfigured,omitempty"`
	CacheConfigured         bool    `json:"cacheConfigured,omitempty"`
	CacheReadConfigured     bool    `json:"cacheReadConfigured,omitempty"`
	CacheCreationConfigured bool    `json:"cacheCreationConfigured,omitempty"`
}

func NormalizeModelPriceContextTiers(tiers []ModelPriceContextTier) ([]ModelPriceContextTier, error) {
	if len(tiers) == 0 {
		return nil, nil
	}
	normalized := append([]ModelPriceContextTier(nil), tiers...)
	sort.Slice(normalized, func(i, j int) bool {
		return normalized[i].ThresholdTokens < normalized[j].ThresholdTokens
	})
	for index, tier := range normalized {
		if tier.ThresholdTokens <= 0 {
			return nil, fmt.Errorf("context tier threshold must be positive: %d", tier.ThresholdTokens)
		}
		if index > 0 && normalized[index-1].ThresholdTokens == tier.ThresholdTokens {
			return nil, fmt.Errorf("duplicate context tier threshold: %d", tier.ThresholdTokens)
		}
		if !validModelPriceRuleValue(tier.Prompt) ||
			!validModelPriceRuleValue(tier.Completion) ||
			!validModelPriceRuleValue(tier.Cache) ||
			!validModelPriceRuleValue(tier.CacheRead) ||
			!validModelPriceRuleValue(tier.CacheCreation) {
			return nil, fmt.Errorf("invalid context tier price at threshold %d", tier.ThresholdTokens)
		}
		if !tier.PromptConfigured && !tier.CompletionConfigured && !tier.CacheConfigured &&
			!tier.CacheReadConfigured && !tier.CacheCreationConfigured {
			return nil, fmt.Errorf("context tier at threshold %d has no configured prices", tier.ThresholdTokens)
		}
	}
	return normalized, nil
}
func NormalizeModelPriceServiceTiers(tiers []ModelPriceServiceTier) ([]ModelPriceServiceTier, error) {
	if len(tiers) == 0 {
		return nil, nil
	}
	normalized := append([]ModelPriceServiceTier(nil), tiers...)
	claimed := make(map[string]int, len(normalized)*2)
	for index := range normalized {
		tier := &normalized[index]
		tier.Mode = strings.ToLower(strings.TrimSpace(tier.Mode))
		tier.ServiceTier = strings.ToLower(strings.TrimSpace(tier.ServiceTier))
		if tier.Mode == "" || tier.ServiceTier == "" {
			return nil, errors.New("service tier mode and provider tier are required")
		}
		if !validModelPriceRuleValue(tier.Prompt) ||
			!validModelPriceRuleValue(tier.Completion) ||
			!validModelPriceRuleValue(tier.Cache) ||
			!validModelPriceRuleValue(tier.CacheRead) ||
			!validModelPriceRuleValue(tier.CacheCreation) {
			return nil, fmt.Errorf("invalid service tier price for %s/%s", tier.Mode, tier.ServiceTier)
		}
		if !tier.PromptConfigured && !tier.CompletionConfigured && !tier.CacheConfigured &&
			!tier.CacheReadConfigured && !tier.CacheCreationConfigured {
			return nil, fmt.Errorf("service tier %s/%s has no configured prices", tier.Mode, tier.ServiceTier)
		}
		for _, identifier := range []string{tier.Mode, tier.ServiceTier} {
			if owner, exists := claimed[identifier]; exists && owner != index {
				return nil, fmt.Errorf("duplicate service tier identifier: %s", identifier)
			}
			claimed[identifier] = index
		}
	}
	sort.Slice(normalized, func(i, j int) bool {
		if normalized[i].Mode != normalized[j].Mode {
			return normalized[i].Mode < normalized[j].Mode
		}
		return normalized[i].ServiceTier < normalized[j].ServiceTier
	})
	return normalized, nil
}
func validModelPriceRuleValue(value float64) bool {
	return value >= 0 && !math.IsNaN(value) && !math.IsInf(value, 0)
}
