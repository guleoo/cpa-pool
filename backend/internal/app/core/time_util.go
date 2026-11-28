package core

import (
	"context"
	"database/sql"
	"encoding/json"
	"math"
	"reflect"
	"sort"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/robfig/cron/v3"
)

var TimeLocation = time.FixedZone("Asia/Shanghai", 8*60*60)

func DBTime(t time.Time) string {
	return t.In(TimeLocation).Format("2006-01-02T15:04:05.999999-07:00")
}

func DBTimePtr(t *time.Time) any {
	if t == nil {
		return nil
	}
	return DBTime(*t)
}

func APIDateTime(t time.Time) string {
	return t.In(TimeLocation).Format("2006-01-02T15:04:05-07:00")
}

func APIDateTimePtr(t *time.Time) *string {
	if t == nil {
		return nil
	}
	formatted := APIDateTime(*t)
	return &formatted
}

func APIDateTimes(times []time.Time) []string {
	formatted := make([]string, 0, len(times))
	for _, value := range times {
		formatted = append(formatted, APIDateTime(value))
	}
	return formatted
}

var timeType = reflect.TypeOf(time.Time{})

func APIJSONValue(value any) any {
	return apiJSONReflectValue(reflect.ValueOf(value))
}

func apiJSONReflectValue(value reflect.Value) any {
	if !value.IsValid() {
		return nil
	}
	if value.Type() == timeType {
		timestamp := value.Interface().(time.Time)
		if timestamp.IsZero() {
			return nil
		}
		return APIDateTime(timestamp)
	}
	switch value.Kind() {
	case reflect.Interface, reflect.Pointer:
		if value.IsNil() {
			return nil
		}
		return apiJSONReflectValue(value.Elem())
	case reflect.Map:
		if value.IsNil() {
			return nil
		}
		result := make(map[string]any, value.Len())
		iter := value.MapRange()
		for iter.Next() {
			key := iter.Key()
			if key.Kind() != reflect.String {
				continue
			}
			result[key.String()] = apiJSONReflectValue(iter.Value())
		}
		return result
	case reflect.Slice, reflect.Array:
		if value.Type().Elem().Kind() == reflect.Uint8 {
			if value.Kind() == reflect.Slice && value.IsNil() {
				return nil
			}
			return value.Interface()
		}
		if value.Kind() == reflect.Slice && value.IsNil() {
			return []any{}
		}
		result := make([]any, 0, value.Len())
		for i := 0; i < value.Len(); i++ {
			result = append(result, apiJSONReflectValue(value.Index(i)))
		}
		return result
	case reflect.Struct:
		return apiJSONStructValue(value)
	default:
		if value.CanInterface() {
			return value.Interface()
		}
		return nil
	}
}

func apiJSONStructValue(value reflect.Value) map[string]any {
	result := map[string]any{}
	valueType := value.Type()
	for i := 0; i < value.NumField(); i++ {
		field := valueType.Field(i)
		if field.PkgPath != "" {
			continue
		}
		name, omitEmpty, ok := jsonFieldName(field)
		if !ok {
			continue
		}
		fieldValue := value.Field(i)
		if omitEmpty && fieldValue.IsZero() {
			continue
		}
		result[name] = apiJSONReflectValue(fieldValue)
	}
	return result
}

func jsonFieldName(field reflect.StructField) (string, bool, bool) {
	tag := field.Tag.Get("json")
	if tag == "-" {
		return "", false, false
	}
	name, options, _ := strings.Cut(tag, ",")
	if name == "" {
		name = field.Name
	}
	omitEmpty := false
	for _, option := range strings.Split(options, ",") {
		if option == "omitempty" {
			omitEmpty = true
			break
		}
	}
	return name, omitEmpty, true
}

func ParseDBTime(value string) (time.Time, bool) {
	text := strings.TrimSpace(value)
	if text == "" {
		return time.Time{}, false
	}
	// Fast path for the canonical timestamp layout written by DBTime().
	if len(text) >= 25 && text[10] == 'T' {
		if parsed, err := time.Parse(time.RFC3339Nano, text); err == nil {
			return parsed.In(TimeLocation), true
		}
	}
	if hasExplicitTimeZone(text) {
		for _, layout := range zonedTimeLayouts() {
			if parsed, err := time.Parse(layout, text); err == nil {
				return parsed.In(TimeLocation), true
			}
		}
	}
	return ParseDBWallClockTime(text)
}

func zonedTimeLayouts() []string {
	return []string{
		time.RFC3339Nano,
		time.RFC3339,
		"2006-01-02 15:04:05.999999999-07:00",
		"2006-01-02 15:04:05.999999-07:00",
		"2006-01-02 15:04:05-07:00",
		"2006-01-02T15:04:05.999999999-0700",
		"2006-01-02T15:04:05.999999-0700",
		"2006-01-02T15:04:05-0700",
		"2006-01-02 15:04:05.999999999-0700",
		"2006-01-02 15:04:05.999999-0700",
		"2006-01-02 15:04:05-0700",
	}
}

func ParseInputTime(value string) (time.Time, bool) {
	text := strings.TrimSpace(value)
	if text == "" {
		return time.Time{}, false
	}
	if hasExplicitTimeZone(text) {
		for _, layout := range zonedTimeLayouts() {
			if parsed, err := time.Parse(layout, text); err == nil {
				return parsed.In(TimeLocation), true
			}
		}
	}
	return ParseDBWallClockTime(text)
}

func hasExplicitTimeZone(value string) bool {
	text := strings.TrimSpace(value)
	if len(text) <= 10 {
		return false
	}
	tail := text[10:]
	return strings.HasSuffix(tail, "Z") || strings.HasSuffix(tail, "z") ||
		strings.Contains(tail, "+") || strings.Contains(tail, "-")
}

func ParseDBWallClockTime(value string) (time.Time, bool) {
	text := strings.TrimSpace(strings.Replace(value, "T", " ", 1))
	for index := 10; index < len(text); index++ {
		switch text[index] {
		case 'Z', 'z', '+', '-':
			text = strings.TrimSpace(text[:index])
			index = len(text)
		}
	}
	layouts := []string{
		"2006-01-02 15:04:05.999999999",
		"2006-01-02 15:04:05.999999",
		"2006-01-02 15:04:05",
		"2006-01-02",
	}
	for _, layout := range layouts {
		if parsed, err := time.ParseInLocation(layout, text, TimeLocation); err == nil {
			return parsed, true
		}
	}
	return time.Time{}, false
}

func TimePtr(value sql.NullString) *time.Time {
	if !value.Valid {
		return nil
	}
	parsed, ok := ParseDBTime(value.String)
	if !ok {
		return nil
	}
	return &parsed
}

func NullableString(value sql.NullString) *string {
	if !value.Valid {
		return nil
	}
	return &value.String
}

func NullableInt(value sql.NullInt64) *int {
	if !value.Valid {
		return nil
	}
	converted := int(value.Int64)
	return &converted
}

func NullableFloat(value sql.NullFloat64) *float64 {
	if !value.Valid {
		return nil
	}
	return &value.Float64
}

func NonBlank(value, fallback string) string {
	if strings.TrimSpace(value) == "" {
		return fallback
	}
	return value
}

func ClampInt(value, minValue, maxValue, fallback int) int {
	if value < minValue || value > maxValue {
		return fallback
	}
	return value
}

func MaxInt(value, minValue, fallback int) int {
	if value < minValue {
		return fallback
	}
	return value
}

func ClampFloat(value, minValue, maxValue, fallback float64) float64 {
	if math.IsNaN(value) || value < minValue || value > maxValue {
		return fallback
	}
	return value
}

func MathRound(value float64, places int) float64 {
	factor := 1.0
	for i := 0; i < places; i++ {
		factor *= 10
	}
	if value >= 0 {
		return float64(int64(value*factor+0.5)) / factor
	}
	return float64(int64(value*factor-0.5)) / factor
}

func NormalizedQuotaAmount(value *float64) (*float64, error) {
	if value == nil {
		return nil, nil
	}
	if math.IsNaN(*value) || math.IsInf(*value, 0) || *value < 0 {
		return nil, ValidationError("额度金额不能小于 0")
	}
	normalized := MathRound(*value, 8)
	if math.IsInf(normalized, 0) {
		return nil, ValidationError("额度金额过大")
	}
	return &normalized, nil
}

func QuotaAmountArg(value *float64) any {
	if value == nil {
		return nil
	}
	return *value
}

func MinQuotaAmount(left, right float64) float64 {
	if left < right {
		return MathRound(left, 8)
	}
	return MathRound(right, 8)
}

func MaxQuotaAmount(left, right float64) float64 {
	if left > right {
		return left
	}
	return right
}

func IsUniqueConstraintError(err error) bool {
	if err == nil {
		return false
	}
	return strings.Contains(strings.ToLower(err.Error()), "unique")
}

func ParseCronExpression(expression string) (cron.Schedule, string, error) {
	normalized := strings.Join(strings.Fields(expression), " ")
	if len(strings.Fields(normalized)) != 5 {
		return nil, normalized, ValidationError("Cron 表达式无效，请使用 5 段格式：分 时 日 月 周")
	}
	parser := cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow)
	schedule, err := parser.Parse(normalized)
	if err != nil {
		return nil, normalized, ValidationError("Cron 表达式无效，请使用 5 段格式：分 时 日 月 周")
	}
	if spec, ok := schedule.(*cron.SpecSchedule); ok {
		spec.Location = TimeLocation
	}
	return schedule, normalized, nil
}

func NextRunTimes(expression string, count int, base time.Time) ([]time.Time, string, error) {
	schedule, normalized, err := ParseCronExpression(expression)
	if err != nil {
		return nil, normalized, err
	}
	if count <= 0 {
		count = 5
	}
	times := make([]time.Time, 0, count)
	next := base.In(TimeLocation)
	for i := 0; i < count; i++ {
		next = schedule.Next(next).In(TimeLocation)
		times = append(times, next)
	}
	return times, normalized, nil
}

func SortedPriorityRules(rules map[string]int) []map[string]any {
	keys := make([]string, 0, len(rules))
	for key := range rules {
		keys = append(keys, key)
	}
	sort.Strings(keys)
	items := make([]map[string]any, 0, len(keys))
	for _, key := range keys {
		items = append(items, map[string]any{"account_type": key, "priority": rules[key]})
	}
	return items
}

func RawJSONStringField(rawJSON, fieldName string) *string {
	var payload map[string]any
	if json.Unmarshal([]byte(rawJSON), &payload) != nil {
		return nil
	}
	value, ok := payload[fieldName]
	if !ok || value == nil {
		return nil
	}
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

type TryLocker interface {
	TryLock() bool
}

func LockUsage(ctx context.Context, mu TryLocker) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if mu.TryLock() {
		return nil
	}
	delay := 5 * time.Millisecond
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
		if mu.TryLock() {
			return nil
		}
		if delay < 40*time.Millisecond {
			delay *= 2
			if delay > 40*time.Millisecond {
				delay = 40 * time.Millisecond
			}
		}
		timer.Reset(delay)
	}
}

func RLockUsage(ctx context.Context, mu *sync.RWMutex) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if mu.TryRLock() {
		return nil
	}
	delay := 5 * time.Millisecond
	timer := time.NewTimer(delay)
	defer timer.Stop()
	for {
		select {
		case <-ctx.Done():
			return ctx.Err()
		case <-timer.C:
		}
		if mu.TryRLock() {
			return nil
		}
		if delay < 40*time.Millisecond {
			delay *= 2
			if delay > 40*time.Millisecond {
				delay = 40 * time.Millisecond
			}
		}
		timer.Reset(delay)
	}
}
