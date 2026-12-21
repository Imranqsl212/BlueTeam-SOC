package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"reflect"
	"strconv"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"bluesoc/internal/app"
	"bluesoc/internal/fleet"
	"bluesoc/internal/model"
)

// Tests never start PostgreSQL or bind a socket, even with the capacity tag.
func TestClosedExecutionGate(t *testing.T) {
	t.Setenv("BLUE_SOC_TEAMLOAD_ALLOW", "*")
	state, code := command(t.Context(), nil)
	if code != 0 || state["status"] != "DRY_RUN" || state["official_team_profile"] != "NOT_RUN" {
		t.Fatal(state)
	}
	for _, args := range [][]string{
		{"-devices=1"}, {"-execute"}, {"-devices=0", "-execute"}, {"-devices=0100"}, {"-devices=+100"},
		{"-devices=100000"}, {"-devices=500"}, {"-profile=team"}, {"-devices=100", "-devices=1000"},
		{"-devices=100", "-execute", "-execute"}, {"-devices=100", "-url=https://example.invalid"},
		{"-db=data"}, {"-seconds=1000"}, {"-devices=100", "-execute"}, {"-profile=team_short", "-devices=100"},
		{"-profile=team_short", "-execute"}, {"-plan=team", "-execute"}, {"-profile=team_short", "-profile=team_short"},
	} {
		result, code := command(t.Context(), args)
		if code != 2 || result["status"] != "BLOCKED" || result["start_utc"] != nil {
			t.Fatal("unexpectedly allowed", args)
		}
	}
	for _, n := range []int{100, 1000, 10000, 500} {
		grant := strconv.Itoa(n)
		flag := "-devices=" + grant
		if n == 500 {
			grant = shortName
			flag = "-profile=" + shortName
		}
		p, execute, err := options([]string{flag, "-execute"})
		if err != nil || !execute || p.Devices != n {
			t.Fatal(p, err)
		}
		free := p.Disk + diskReserve
		if p.permit(true, grant, free) != nil || p.permit(false, grant, free) == nil || p.permit(true, "", free) == nil || p.permit(true, "team", free) == nil || p.permit(true, grant, free-1) == nil {
			t.Fatal("grant or resource gate mismatch")
		}
		p.Seconds++
		if p.permit(true, grant, free) == nil {
			t.Fatal("plan drift accepted")
		}
	}
}

func TestPacingStopsOnFirstFailure(t *testing.T) {
	var calls atomic.Int32
	sentinel := errors.New("stop test")
	if err := paced(t.Context(), 100, func(context.Context, int) error {
		calls.Add(1)
		return sentinel
	}); !errors.Is(err, sentinel) || calls.Load() > workers {
		t.Fatal("continued after failed batch", err, calls.Load())
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if err := paced(ctx, 100, func(context.Context, int) error { t.Error("started cancelled work"); return nil }); !errors.Is(err, context.Canceled) {
		t.Fatal(err)
	}
}

func TestPacketMixAndConflict(t *testing.T) {
	d := fleet.Device{ID: strings.Repeat("d", 32), Spec: fleet.Spec{Alias: "sample"}}
	rows := 0
	for i := range 100 {
		data := packet(d, i)
		if !reflect.DeepEqual(data, packet(d, i)) {
			t.Fatal("retry bytes changed")
		}
		rows += len(data)
		for j, row := range data {
			var fields struct {
				Kind, Name string
				Sequence   int
			}
			if err := json.Unmarshal(row, &fields); err != nil || fields.Sequence != j+1 ||
				j == 0 && fields.Kind != "endpoint_health" ||
				j == 1 && (i%10 != 0 || fields.Kind != "process_start" || (fields.Name == "sleep") != (i == 0)) {
				t.Fatal("unexpected batch", i, j)
			}
		}
	}
	if rows != 110 || string(packet(d, 0)[0]) == string(packet(d, 1)[0]) {
		t.Fatal("mix or conflict changed")
	}
}

func TestStreamRequiresEveryOriginal(t *testing.T) {
	stamp := time.Now().Add(-time.Second).UTC().Format(time.RFC3339Nano)
	payload := func(id, source string) string {
		item := app.LiveEvent{Cursor: "cursor", Event: model.Event{
			Workspace: workspace, ID: id, Source: "authenticated-endpoint", Ingested: stamp, Hash: "envelope-" + id,
			Attrs: map[string]any{"original": source, "original_sha256": hash([]byte(source))},
		}}
		body, err := json.Marshal(item)
		if err != nil {
			t.Fatal(err)
		}
		return "id: cursor\nevent: telemetry\ndata: " + string(body) + "\n\n"
	}
	a, b := payload("a", "one"), payload("b", "two")
	expected := map[string]string{"a": hash([]byte("one")), "b": hash([]byte("two"))}
	for _, bad := range []string{
		"", a, a + a, b + payload("a", "changed"), payload("x", "one") + b,
		"data: " + strings.Repeat("x", maxResponse) + "\n", strings.Replace(a, "authenticated-endpoint", "other", 1) + b,
		strings.Replace(a, workspace, "fleet-outside", 1) + b,
	} {
		if new(stream).read(strings.NewReader(bad), workspace, expected) == nil {
			t.Fatal("accepted unexpected stream")
		}
	}
	got := new(stream)
	if err := got.read(strings.NewReader("retry: 1000\n\n"+a+b), workspace, expected); err != nil || len(got.records) != 2 || got.records[1].digest != "envelope-b" {
		t.Fatal(err)
	}
	if streamReport([]*stream{got}, 4)["missing_at_close"] != 2 {
		t.Fatal("missing stream lost")
	}
}

func TestNearestRank(t *testing.T) {
	values := make([]time.Duration, 100)
	for i := range values {
		values[i] = time.Duration(100-i) * time.Millisecond
	}
	d := distribution(values)
	if d["samples"] != 100 || d["p50_ms"] != float64(50) || d["p95_ms"] != float64(95) || d["p99_ms"] != float64(99) || values[0] != 100*time.Millisecond {
		t.Fatal(d)
	}
}

func TestShortPayloadsAndOwnership(t *testing.T) {
	nodes := make([]partition, spaces)
	for i := range nodes {
		n := &nodes[i]
		n.expected = map[string]string{}
		for j := range n.devices {
			n.devices[j].Device = fleet.Device{
				ID:   fmt.Sprintf("%032x", i*devicesPerSpace+j),
				Spec: fleet.Spec{Alias: fmt.Sprintf("load-%05d", j)},
			}
		}
	}
	for i := range shortSeconds * rate {
		n := &nodes[target(i)]
		before := len(n.expected)
		packet := n.event()
		var row struct {
			ID       string `json:"device_id"`
			Sequence int
			Kind     string
		}
		if len(packet.row) != 1024 || json.Unmarshal(packet.row, &row) != nil || row.ID != n.devices[packet.device].Device.ID ||
			len(n.expected) != before+1 || n.expected[row.ID+":"+strconv.Itoa(row.Sequence)] != hash(packet.row) ||
			(row.Kind == "process_start") != (before == 0) {
			t.Fatal("payload identity, size, kind or sequence mismatch", i)
		}
	}
	if nodes[0].events != 1200 {
		t.Fatal("incorrect hot workspace share")
	}
}

func TestDeploymentMatchesPinnedTeamProfile(t *testing.T) {
	source, err := os.ReadFile("../capacity/profiles.yaml")
	if err != nil || hash(source) != profileDigest {
		t.Fatal("review team assignment against current profile", err)
	}
	plan, exit := command(t.Context(), []string{"-plan=team"})
	if exit != 0 || plan["status"] != "DRY_RUN" || plan["execution_enabled"] != false || plan["expected_stream_frames"] != 195000 || plan["heartbeats"] != 5000 {
		t.Fatal("wrong plan", plan)
	}
	for _, seconds := range []int{30, 600} {
		p := deployment(seconds)
		var accounts, sessions, streams, devices, events int
		for i, part := range p["assignment"].([]object) {
			rows := part["events"].(int)
			if i == 0 && rows != 40*seconds || i > 0 && math.Abs(float64(rows)-float64(60*seconds)/19) >= 1 {
				t.Fatal("wrong split", i, rows)
			}
			events += rows
			accounts += part["accounts"].(int)
			sessions += part["logical_sessions"].(int)
			devices += part["devices"].(int)
			streams += part["streams"].(int)
		}
		if accounts != 1000 || sessions != 100 || streams != 60 || devices != 500 || events != seconds*100 {
			t.Fatal("wrong totals")
		}
		want := map[string]int{"edit_case": 5, "open_evidence": 20, "dashboard": 25, "list_cases": 15, "search": 35}
		for key, n := range want {
			want[key] = n * (seconds / 30)
		}
		if !reflect.DeepEqual(want, p["interaction_mix_counts"]) {
			t.Fatal("wrong mix")
		}
	}
}
