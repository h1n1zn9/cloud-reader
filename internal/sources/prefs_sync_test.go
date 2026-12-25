package sources

import "testing"

func TestAllPrefsReturnsAllPrefs(t *testing.T) {
	m := &Manager{prefs: map[string]map[string]any{
		"1827634460": {
			"_cookie":     "cf_clearance=x",
			"_userAgent":  "UA/1",
			"readingMode": "mobile",
			"enabled":     true,
			"nested":      map[string]any{"a": []any{1.0, "b"}},
		},
		"2": {"readingMode": "desktop"},
		"3": {"_cookie": "", "_userAgent": ""},
	}}
	out := m.AllPrefs()
	if len(out) != 3 {
		t.Fatalf("want 3 sources, got %v", out)
	}
	if out["1827634460"]["_cookie"] != "cf_clearance=x" || out["1827634460"]["_userAgent"] != "UA/1" {
		t.Fatalf("pair not preserved: %v", out["1827634460"])
	}
	if out["1827634460"]["readingMode"] != "mobile" || out["1827634460"]["enabled"] != true {
		t.Fatalf("plugin prefs not synced: %v", out["1827634460"])
	}
	if out["2"]["readingMode"] != "desktop" {
		t.Fatalf("pref-only source missing: %v", out)
	}
	// Cleared values must propagate, not vanish.
	if v, ok := out["3"]["_cookie"]; !ok || v != "" {
		t.Fatalf("cleared cookie should be present and empty: %v", out["3"])
	}
	// Deep copy: mutating the result must not touch stored prefs.
	out["1827634460"]["nested"].(map[string]any)["a"].([]any)[0] = 99.0
	if m.prefs["1827634460"]["nested"].(map[string]any)["a"].([]any)[0] != 1.0 {
		t.Fatal("AllPrefs must deep-copy nested values")
	}
}
