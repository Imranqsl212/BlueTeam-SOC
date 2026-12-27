package detect

import (
	"bluesoc/internal/model"
	"encoding/json"
	"testing"
)

func TestStatusClassUsesGatewayCode(t *testing.T) {
	const text = `title: Gateway response
id: gateway
logsource:
    product: bluesoc-service
    category: http_request
detection:
    selection:
        http_status_class: 5xx
    condition: selection
`
	rule, err := Parse(text)
	if err != nil {
		t.Fatal(err)
	}
	for _, tc := range []struct {
		code     any
		expected string
	}{
		{100, "1xx"}, {float64(201), "2xx"}, {int64(400), "4xx"}, {json.Number("503"), "5xx"}, {599, "5xx"}, {99, ""}, {nil, ""}, {600, ""}, {"503", ""}, {502.9, ""}, {true, ""}, {json.Number("5a"), ""},
	} {
		e := model.Event{Product: "bluesoc-service", Kind: "http_request", Attrs: map[string]any{"status": tc.code, "http_status_class": "5xx"}}
		tr := rule.Eval(e)
		if tr.Match != (tc.expected == "5xx") || tr.Predicates[0].Actual != tc.expected || (tr.Predicates[0].State == "missing") != (tc.expected == "") {
			t.Fatal(tc, tr)
		}
		e.Kind = "login"
		if rule.Eval(e).Match {
			t.Fatal("category mismatch")
		}
	}
}
