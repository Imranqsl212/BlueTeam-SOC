package app

import (
	"strings"
	"testing"
)

func TestProviderDefaultsPersonalExplicitAndRevalidated(t *testing.T) {
	a := newAnalysisAPI(t)
	local := newOllamaLab(t, "desk", false)
	other := newOllamaLab(t, "spare", false)
	paid := newOllamaLab(t, "metered", true)
	setup := func(l *ollamaLab) {
		t.Helper()
		cfg := providerConfig{Workspace: Demo, Tokens: 512, Budget: 10, Providers: []providerSpec{l.spec, other.spec, paid.spec}}
		alt := cfg
		alt.Workspace = otherAnalysisSpace
		if err := a.store.configureProfiles(t.Context(), []providerConfig{cfg, alt}, false); err != nil {
			t.Fatal(err)
		}
	}
	setup(local)
	const path = "providers/defaults"
	c := choice{"desk", labModel}
	d := modelDefaults{[]choice{c, {"spare", labModel}}, map[string]choice{"triage": c}, 1}
	a.call("read", Demo, path, d, 403, nil)
	a.call("jade", Demo, path, d, 200, nil)
	for _, body := range []any{obj{"routes": []choice{c, c}}, obj{"routes": []choice{{"desk", "missing"}}}, obj{"reviewers": d.Reviewers}, obj{"review_budget": 1, "reviewers": obj{"unknown": c}}, obj{"url": local.spec.Base}} {
		a.call("jade", Demo, path, body, 400, nil)
	}
	a.call("jade", Demo, path, obj{"routes": []choice{{"metered", labModel}}}, 403, nil)
	a.call("jade", Demo, path, obj{"review_budget": 1, "reviewers": obj{"triage": choice{"metered", labModel}}}, 403, nil)
	for _, pair := range [][2]string{{"teal", Demo}, {"jade", otherAnalysisSpace}} {
		if strings.Contains(a.call(pair[0], pair[1], "providers", nil, 200, nil), "defaults") {
			t.Fatal("cross-scope choices")
		}
	}
	var got struct {
		Defaults modelDefaults `json:"defaults"`
	}
	a.call("jade", Demo, "providers", nil, 200, &got)
	if encode(got.Defaults) != encode(d) {
		t.Fatal("saved plan changed")
	}
	var raw string
	if err := a.store.DB.QueryRow("SELECT data FROM history WHERE w=? AND case_id GLOB '@ai-defaults:*'", Demo).Scan(&raw); err != nil || strings.Contains(raw, local.spec.Base) || strings.Contains(raw, local.spec.Key) {
		t.Fatal("private selection persistence")
	}
	changed := newOllamaLab(t, "desk", false)
	setup(changed)
	info := a.call("jade", Demo, "providers", nil, 200, nil)
	if !strings.Contains(info, `"defaults_unavailable":true`) || strings.Contains(info, `"defaults":`) {
		t.Fatal("reused selection with changed origin")
	}
	a.call("jade", Demo, path, obj{}, 200, nil)
	setup(local)
	if strings.Contains(a.call("jade", Demo, "providers", nil, 200, nil), "defaults") {
		t.Fatal("choices were not removed")
	}
	for _, lab := range []*ollamaLab{local, other, changed, paid} {
		if lab.runs.Load() != 0 || lab.catalog.Load() != 0 {
			t.Fatal("saving defaults contacted a provider")
		}
	}
}
