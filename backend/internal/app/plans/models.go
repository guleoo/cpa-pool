package plans

import (
	"database/sql/driver"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"

	"cpa-pool/backend/internal/app/core"
)

const (
	planMinPriority      = 0
	planMaxPriority      = 100
	planMaxAllowedModels = 200
)

// modelList is a plan's allowed models, stored as a JSON array. Empty allows
// every model. A trailing "*" matches by prefix. Matching mirrors the router
// plugin's normalizeModelName so routing and billing agree.
type modelList []string

func (m *modelList) Scan(src any) error {
	var raw string
	switch v := src.(type) {
	case nil:
		*m = nil
		return nil
	case string:
		raw = v
	case []byte:
		raw = string(v)
	default:
		return fmt.Errorf("allowed_models_json: unsupported type %T", src)
	}
	raw = strings.TrimSpace(raw)
	if raw == "" {
		*m = nil
		return nil
	}
	var out []string
	if err := json.Unmarshal([]byte(raw), &out); err != nil {
		return fmt.Errorf("allowed_models_json: %w", err)
	}
	*m = out
	return nil
}

func (m modelList) Value() (driver.Value, error) {
	if len(m) == 0 {
		return "[]", nil
	}
	b, err := json.Marshal([]string(m))
	return string(b), err
}

// Slice returns the list for JSON output, never nil.
func (m modelList) Slice() []string {
	if len(m) == 0 {
		return []string{}
	}
	return append([]string(nil), m...)
}

// Allows reports whether the plan may serve model.
func (m modelList) Allows(model string) bool {
	if len(m) == 0 {
		return true
	}
	name := normalizeModelName(model)
	if name == "" {
		return true
	}
	for _, pattern := range m {
		p := normalizeModelName(pattern)
		if prefix, ok := strings.CutSuffix(p, "*"); ok {
			if strings.HasPrefix(name, prefix) {
				return true
			}
		} else if p == name {
			return true
		}
	}
	return false
}

// normalizeModelName lower-cases a model name and drops a reasoning suffix
// such as "(high)". Keep in sync with cpa-pool-router.
func normalizeModelName(model string) string {
	m := strings.ToLower(strings.TrimSpace(model))
	if i := strings.LastIndexByte(m, '('); i > 0 && strings.HasSuffix(m, ")") {
		m = strings.TrimSpace(m[:i])
	}
	return m
}

func cleanAllowedModels(in []string) (modelList, error) {
	seen := map[string]struct{}{}
	out := make(modelList, 0, len(in))
	for _, raw := range in {
		m := normalizeModelName(raw)
		if m == "" {
			continue
		}
		if m == "*" {
			// "*" allows every model, which is the same as no restriction.
			return nil, nil
		}
		if strings.Contains(strings.TrimSuffix(m, "*"), "*") {
			return nil, core.ValidationError(fmt.Sprintf("模型 %q 无效：通配符 * 只能放在末尾", raw))
		}
		if _, dup := seen[m]; dup {
			continue
		}
		seen[m] = struct{}{}
		out = append(out, m)
	}
	if len(out) > planMaxAllowedModels {
		return nil, core.ValidationError(fmt.Sprintf("可用模型最多 %d 个", planMaxAllowedModels))
	}
	sort.Strings(out)
	if len(out) == 0 {
		return nil, nil
	}
	return out, nil
}

// planChargeKey orders a member's overlapping plans for billing.
type planChargeKey struct {
	exhausted  bool
	priority   int
	restricted bool
	cycleEnd   time.Time
	id         int
}

// planChargeBefore reports whether plan a is charged before plan b: plans
// with balance first, then higher priority, then plans limited to specific
// models (so a model-specific plan is used for its models before a general
// one), then the cycle that ends soonest (never-ending last), then the oldest.
func planChargeBefore(a, b planChargeKey) bool {
	if a.exhausted != b.exhausted {
		return !a.exhausted
	}
	if a.priority != b.priority {
		return a.priority > b.priority
	}
	if a.restricted != b.restricted {
		return a.restricted
	}
	if !a.cycleEnd.Equal(b.cycleEnd) {
		return !a.cycleEnd.IsZero() && (b.cycleEnd.IsZero() || a.cycleEnd.Before(b.cycleEnd))
	}
	return a.id < b.id
}
