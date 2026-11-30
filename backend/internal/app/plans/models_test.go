package plans

import (
	"sort"
	"testing"
	"time"
)

func TestModelListAllows(t *testing.T) {
	var all modelList
	if !all.Allows("anything") {
		t.Fatal("an empty list must allow every model")
	}
	m := modelList{"gpt-6.2-sol", "claude-opus-*"}
	for _, model := range []string{"gpt-6.2-sol", "GPT-6.2-Sol(high)", "claude-opus-5", ""} {
		if !m.Allows(model) {
			t.Fatalf("%q should be allowed", model)
		}
	}
	for _, model := range []string{"gpt-6.2-astra", "gpt-6.2-sol-mini", "claude-sonnet-5"} {
		if m.Allows(model) {
			t.Fatalf("%q should not be allowed", model)
		}
	}
}

func TestModelListRoundTrip(t *testing.T) {
	v, err := modelList{"b", "a"}.Value()
	if err != nil || v != `["b","a"]` {
		t.Fatalf("Value = %v, %v", v, err)
	}
	empty, _ := modelList(nil).Value()
	if empty != "[]" {
		t.Fatalf("empty Value = %v", empty)
	}
	var got modelList
	if err := got.Scan(`["x","y"]`); err != nil || len(got) != 2 || got[1] != "y" {
		t.Fatalf("Scan = %v, %v", got, err)
	}
	if err := got.Scan("[]"); err != nil || len(got) != 0 {
		t.Fatalf("Scan empty = %v, %v", got, err)
	}
}

func TestCleanAllowedModels(t *testing.T) {
	got, err := cleanAllowedModels([]string{" GPT-6.2-Sol(high) ", "gpt-6.2-sol", "", "claude-*"})
	if err != nil || len(got) != 2 || got[0] != "claude-*" || got[1] != "gpt-6.2-sol" {
		t.Fatalf("clean = %v, %v", got, err)
	}
	if got, err := cleanAllowedModels([]string{"a", "*"}); err != nil || got != nil {
		t.Fatalf(`"*" should mean no restriction: %v, %v`, got, err)
	}
	if _, err := cleanAllowedModels([]string{"gpt-*-sol"}); err == nil {
		t.Fatal("a wildcard in the middle should be rejected")
	}
}

func TestPlanChargeOrder(t *testing.T) {
	soon := time.Unix(1_000, 0)
	later := time.Unix(2_000, 0)
	keys := []planChargeKey{
		{id: 1, cycleEnd: soon},                                   // general, ends soon
		{id: 2, restricted: true, cycleEnd: later},                // model-specific
		{id: 3, priority: 5},                                      // high priority, never ends
		{id: 4, exhausted: true, priority: 100, restricted: true}, // exhausted
		{id: 5, cycleEnd: later},                                  // general, ends later
		{id: 6},                                                   // general, never ends
	}
	sort.SliceStable(keys, func(i, j int) bool { return planChargeBefore(keys[i], keys[j]) })
	want := []int{3, 2, 1, 5, 6, 4}
	for i, k := range keys {
		if k.id != want[i] {
			got := make([]int, len(keys))
			for j, kk := range keys {
				got[j] = kk.id
			}
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}
