package planner

import (
	"fmt"
	"reflect"
	"sort"

	"github.com/LucasAVAsco/actqemu/internal/workflow/model"
)

// ExpandMatrix expands a job's strategy.matrix into deterministic combinations:
// 1. Cartesian product of sorted dimension keys
// 2. Filter out any combination matching an exclude rule
// 3. Apply include rules (augment matching combinations or append as new combinations)
func ExpandMatrix(strategy *model.Strategy) ([]map[string]any, error) {
	if strategy == nil || strategy.Matrix == nil {
		return []map[string]any{{}}, nil
	}
	m := strategy.Matrix

	keys := make([]string, 0, len(m.Dimensions))
	for k := range m.Dimensions {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	var combos []map[string]any
	if len(keys) > 0 {
		combos = []map[string]any{{}}
		for _, k := range keys {
			vals := m.Dimensions[k]
			if len(vals) == 0 {
				return nil, fmt.Errorf("matrix dimension %q must not be empty", k)
			}
			next := make([]map[string]any, 0, len(combos)*len(vals))
			for _, existing := range combos {
				for _, v := range vals {
					cp := cloneMap(existing)
					cp[k] = v
					next = append(next, cp)
				}
			}
			combos = next
		}
	}

	// Apply exclude rules.
	if len(m.Exclude) > 0 && len(combos) > 0 {
		filtered := make([]map[string]any, 0, len(combos))
		for _, c := range combos {
			if !matchesAnyExclude(c, m.Exclude) {
				filtered = append(filtered, c)
			}
		}
		combos = filtered
	}

	// Apply include rules (per GitHub Actions spec).
	for _, inc := range m.Include {
		matchedAny := false
		for i, c := range combos {
			if matchesExistingKeys(c, inc) {
				matchedAny = true
				for k, v := range inc {
					combos[i][k] = v
				}
			}
		}
		if !matchedAny {
			combos = append(combos, cloneMap(inc))
		}
	}

	if len(combos) == 0 {
		return nil, nil
	}
	return combos, nil
}

func matchesAnyExclude(combo map[string]any, excludes []map[string]any) bool {
	for _, exc := range excludes {
		if len(exc) == 0 {
			continue
		}
		match := true
		for k, v := range exc {
			cv, ok := combo[k]
			if !ok || !matrixValuesEqual(cv, v) {
				match = false
				break
			}
		}
		if match {
			return true
		}
	}
	return false
}

// matchesExistingKeys checks whether every key in inc that is already present in combo has the same value.
func matchesExistingKeys(combo, inc map[string]any) bool {
	if len(combo) == 0 {
		return false
	}
	shared := 0
	for k, iv := range inc {
		if cv, ok := combo[k]; ok {
			shared++
			if !matrixValuesEqual(cv, iv) {
				return false
			}
		}
	}
	return shared > 0
}

func matrixValuesEqual(a, b any) bool {
	if reflect.DeepEqual(a, b) {
		return true
	}
	return fmt.Sprintf("%v", a) == fmt.Sprintf("%v", b)
}

func cloneMap(src map[string]any) map[string]any {
	dst := make(map[string]any, len(src))
	for k, v := range src {
		dst[k] = v
	}
	return dst
}
