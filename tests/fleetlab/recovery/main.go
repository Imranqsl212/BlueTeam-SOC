// A single-use peer for tests/browser/fleet-recovery.mjs. It creates no device
// files, starts no collector and reads no host information. Both source rows
// are fixed test inputs. Only an in-memory identity links the three steps.
package main

import (
	"bufio"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"time"

	"bluesoc/internal/fleet"
)

const (
	alias     = "recovery-fixture"
	workspace = "fleet-recovery"
	version   = "0.2.0"
)

type invitation struct {
	fleet.Grant
	Alias    string
	OS       string
	Arch     string
	Profile  string
	CA       string `json:"ca_pem"`
	Origin   string
	Expected string `json:"expected_device_id"`
}

func (g invitation) valid(origin string) bool {
	return g.Origin == origin && g.Alias == alias && g.OS == "linux" &&
		g.Arch == "arm64" && g.Profile == "minimal" && g.CA != "" &&
		g.Expected == g.ExpectedDeviceID()
}

func deliver(ctx context.Context, g invitation, id fleet.Identity, sequence int) bool {
	row := map[string]any{
		"schema": 1, "device_id": id.Device.ID, "host_alias": alias,
		"kind": "connection_test", "sequence": sequence,
		"observed_unix_ms": 1780300800000 + int64(sequence),
	}
	if sequence == 2 {
		for key, value := range map[string]any{
			"kind": "endpoint_health", "os": "linux", "arch": "aarch64",
			"collector_version": version, "collection_profile": "minimal", "logical_cpus": 2,
			"collector_uptime_ms": 1000, "collector_cpu_user_ms": 1, "collector_cpu_system_ms": 0,
			"collector_max_rss_bytes": 4096, "collector_resource_visibility": "available",
			"process_count": 0, "process_visibility": "disabled", "process_error": nil,
			"metrics_visibility": "disabled", "process_scope": "none", "network_visibility": "disabled",
			"security_event_visibility": "disabled", "software_visibility": "disabled",
		} {
			row[key] = value
		}
	}
	data, err := json.Marshal(row)
	if err != nil {
		return false
	}
	receipt, err := fleet.Send(ctx, g.Origin, g.CA, id, []json.RawMessage{data}, version)
	return err == nil && receipt.Accepted == 1 && receipt.Duplicates == 0
}

func run(ctx context.Context) bool {
	port, err := strconv.ParseUint(os.Getenv("BLUE_SOC_RECOVERY_PORT"), 10, 16)
	if err != nil || port < 1024 || len(os.Args) != 1 {
		return false
	}
	origin := "https://127.0.0.1:" + strconv.FormatUint(port, 10)
	input := bufio.NewScanner(io.LimitReader(os.Stdin, 16<<10))
	var pair struct{ Old, Current invitation }
	if !input.Scan() || json.Unmarshal(input.Bytes(), &pair) != nil ||
		!pair.Old.valid(origin) || !pair.Current.valid(origin) ||
		pair.Old.CA != pair.Current.CA || pair.Old.Expected == pair.Current.Expected {
		return false
	}

	if _, err := fleet.Enroll(ctx, origin, pair.Old.CA, pair.Old.Token); !errors.Is(err, fleet.ErrDenied) {
		return false
	}
	id, err := fleet.Enroll(ctx, origin, pair.Current.CA, pair.Current.Token)
	d := id.Device
	if err != nil || d.ID != pair.Current.Expected || d.Workspace != workspace ||
		d.Alias != alias || d.OS != "linux" || d.Arch != "arm64" || d.Profile != "minimal" {
		return false
	}
	fmt.Println("enrolled")
	for index, stage := range []string{"verify", "health"} {
		if !input.Scan() || input.Text() != stage || !deliver(ctx, pair.Current, id, index+1) {
			return false
		}
		fmt.Println(stage)
	}
	return true
}

func main() {
	ctx, cancel := context.WithTimeout(context.Background(), 45*time.Second)
	defer cancel()
	// Also bound time spent waiting for browser acknowledgements on stdin.
	timer := time.AfterFunc(50*time.Second, func() { os.Exit(1) })
	defer timer.Stop()
	if !run(ctx) {
		os.Exit(1)
	}
}
