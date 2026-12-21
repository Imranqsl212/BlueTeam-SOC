package releasegate

import (
	"bytes"
	"strings"
	"testing"
	"time"
)

const independentDigestA = "sha256:aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"
const independentDigestB = "sha256:bbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbbb"

func independentEnvelope(t *testing.T, statuses map[string]Status, requiredScope ...string) map[string]any {
	t.Helper()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	envelope := decodeFixture(t, gateFixture(statuses, now))
	for _, value := range envelope["gates"].([]any) {
		gate := value.(map[string]any)
		if gate["status"] == string(Pass) {
			gate["candidate_digest"] = independentDigestA
		}
	}
	if requiredScope != nil {
		envelope["required_scope_gates"] = requiredScope
	}
	return envelope
}

func checkIndependentEnvelope(t *testing.T, envelope map[string]any) (Result, error) {
	t.Helper()
	now := time.Date(2026, 12, 18, 12, 0, 0, 0, time.UTC)
	return Check(bytes.NewReader(encodeFixture(t, envelope)), Options{Now: now})
}

func TestIndependentPassEvidenceRequiresOneCandidateDigest(t *testing.T) {
	t.Run("contradictory digest", func(t *testing.T) {
		envelope := independentEnvelope(t, nil)
		envelope["gates"].([]any)[1].(map[string]any)["candidate_digest"] = independentDigestB
		_, err := checkIndependentEnvelope(t, envelope)
		if err == nil || !strings.Contains(err.Error(), "candidate_digest contradicts") {
			t.Fatalf("contradictory candidate digests were accepted: %v", err)
		}
	})

	t.Run("invalid digest", func(t *testing.T) {
		envelope := independentEnvelope(t, nil)
		envelope["gates"].([]any)[0].(map[string]any)["candidate_digest"] = "SHA256:not-a-digest"
		_, err := checkIndependentEnvelope(t, envelope)
		if err == nil || !strings.Contains(err.Error(), "candidate_digest must be sha256") {
			t.Fatalf("invalid candidate digest was accepted: %v", err)
		}
	})
}

func TestIndependentAdvertisedScopeGatesBecomeMandatory(t *testing.T) {
	statuses := make(map[string]Status)
	for number := 16; number <= lastGate; number++ {
		statuses[expectedID(number)] = NotRun
	}

	t.Run("unadvertised scopes remain optional", func(t *testing.T) {
		result, err := checkIndependentEnvelope(t, independentEnvelope(t, statuses))
		if err != nil {
			t.Fatal(err)
		}
		if !result.Ready || len(result.ScopeUnresolved) != lastGate-lastCore {
			t.Fatalf("unexpected optional-scope result: %+v", result)
		}
	})

	t.Run("advertised unresolved scope blocks readiness", func(t *testing.T) {
		envelope := independentEnvelope(t, statuses, "G16", "G20")
		result, err := checkIndependentEnvelope(t, envelope)
		if err != nil {
			t.Fatal(err)
		}
		if result.Ready {
			t.Fatalf("advertised unresolved scope was release-ready: %+v", result)
		}
	})

	t.Run("advertised passing scopes permit readiness", func(t *testing.T) {
		passing := make(map[string]Status, len(statuses))
		for id, status := range statuses {
			passing[id] = status
		}
		delete(passing, "G16")
		delete(passing, "G20")
		result, err := checkIndependentEnvelope(t, independentEnvelope(t, passing, "G16", "G20"))
		if err != nil {
			t.Fatal(err)
		}
		if !result.Ready {
			t.Fatalf("passing advertised scopes did not permit readiness: %+v", result)
		}
	})
}

func TestIndependentRequiredScopeGateListRejectsInvalidIDs(t *testing.T) {
	tests := []struct {
		name string
		ids  []string
		want string
	}{
		{name: "core", ids: []string{"G15"}, want: "scope gate must be G16-G25"},
		{name: "unknown", ids: []string{"G26"}, want: "unknown required scope gate"},
		{name: "duplicate", ids: []string{"G16", "G16"}, want: "duplicate required scope gate"},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			_, err := checkIndependentEnvelope(t, independentEnvelope(t, nil, test.ids...))
			if err == nil || !strings.Contains(err.Error(), test.want) {
				t.Fatalf("required scope list %v: want %q, got %v", test.ids, test.want, err)
			}
		})
	}
}

func TestIndependentConsistentFullRegisterPasses(t *testing.T) {
	result, err := checkIndependentEnvelope(t, independentEnvelope(t, nil, "G16", "G25"))
	if err != nil {
		t.Fatal(err)
	}
	if !result.Valid || !result.Ready || result.Passed != lastGate {
		t.Fatalf("unexpected full-register result: %+v", result)
	}
}
