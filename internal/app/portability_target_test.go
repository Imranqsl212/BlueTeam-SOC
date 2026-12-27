package app

import (
	"strings"
	"testing"
)

func TestBundleRecipientVersion(t *testing.T) {
	const w = serviceTestSpace
	t.Run("process", func(t *testing.T) {
		s := automationStore(t)
		_, saved := impactDemo(t, s)
		checkBundleTarget(t, s, Demo, saved, true)
	})
	t.Run("application", func(t *testing.T) {
		f, _, _, saved := prepareTestExample(t)
		checkBundleTarget(t, f.s, w, saved, true)
	})
	t.Run("gateway", func(t *testing.T) {
		f, _, saved := impactGatewayCase(t)
		checkBundleTarget(t, f.s, w, saved, false)
	})
}

func checkBundleTarget(t *testing.T, s *Store, w string, saved Test, compatible bool) {
	t.Helper()
	var untouched obj
	post := func(path string, data obj, code int, out any) {
		t.Helper()
		fileAPI(t, s, w, "POST", "bundles/"+path, data, "", code, out)
	}
	post("preview", obj{"id": saved.ID}, 200, &untouched)
	current, ok := untouched["data"].(string)
	if len(untouched) != 1 || !ok || !strings.Contains(current, `"mapping":"event-attrs/2"`) {
		t.Fatal("default preview must remain a direct inspect or open request")
	}
	post("inspect", untouched, 200, nil)
	type preview struct {
		Data     string `json:"data"`
		Supports *bool  `json:"supports_rc3"`
	}
	check := func(mapping, want string) {
		t.Helper()
		var p preview
		post("preview", obj{"id": saved.ID, "mapping": mapping}, 200, &p)
		if p.Data != want || p.Supports == nil || *p.Supports != compatible {
			t.Fatal("recipient setting changed payload or reported unsupported compatibility")
		}
		post("inspect", obj{"data": p.Data}, 200, nil)
	}
	check("event-attrs/2", current)
	if compatible {
		check("event-attrs/1", strings.Replace(current, "event-attrs/2", "event-attrs/1", 1))
	} else {
		post("preview", obj{"id": saved.ID, "mapping": "event-attrs/1"}, 400, nil)
	}
	post("preview", obj{"id": saved.ID, "mapping": "unknown"}, 400, nil)
	for _, op := range []string{"inspect", "open"} {
		post(op, obj{"data": current, "mapping": "event-attrs/1"}, 400, nil)
	}
	check("event-attrs/2", current)
}
