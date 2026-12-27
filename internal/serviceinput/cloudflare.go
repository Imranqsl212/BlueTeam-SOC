package serviceinput

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"slices"
	"strconv"
	"strings"
	"time"
)

// Named decisions and product categories from the zone firewall_events
// dataset. Keep unknown and new values out until their meaning is reviewed.
// See docs/service-input-cloudflare.md for the supported export profile.
var edgeActions = []string{
	"allow", "block", "bypass", "challenge", "challengebypassed", "challengesolved",
	"connectionclose", "jschallenge", "jschallengebypassed", "jschallengesolved", "log",
	"managedchallenge", "managedchallengebypassed", "managedchallengeinteractivesolved",
	"managedchallengenoninteractivesolved", "precursorinterstitialpagebypassed",
	"precursorinterstitialpageissuancewithheld", "precursorinterstitialpageissued",
	"precursorinterstitialpagesolved",
}

var edgeSources = []string{
	"apishield", "apishieldschemavalidation", "apishieldsequencemitigation",
	"apishieldtokenvalidation", "asn", "bic", "botfight", "botmanagement", "country", "dlp",
	"firewallcustom", "firewallmanaged", "firewallrules", "hot", "ip", "iprange", "l7ddos",
	"ratelimit", "securitylevel", "uablock", "validation", "waf", "zonelockdown",
}

// ValidEdgeAction accepts only an exact Cloudflare firewall result code.
func ValidEdgeAction(action string) bool { return slices.Contains(edgeActions, action) }

// ValidEdgeSource accepts only an exact Cloudflare firewall product code.
func ValidEdgeSource(source string) bool { return slices.Contains(edgeSources, source) }

var (
	rayToken     = regexp.MustCompile("^[0-9a-fA-F]{16}$")
	edgeToken    = regexp.MustCompile("^[0-9a-f]{64}$")
	errEdgeClock = errors.New("expected a Cloudflare event time in RFC3339 or integer Unix seconds or nanoseconds")
	errEdgeData  = errors.New("check the firewall source, action and integer MatchIndex")
)

// The default Logpush timestamp can be integer unixnano. A float would
// round adjacent observations to the same time and identity.
func edgeClock(raw json.RawMessage, original bool) (string, error) {
	if len(raw) > 0 && raw[0] == '"' {
		s, err := timestamp(fields{"ts": raw}, "cloudflare")
		if err != nil || !original && !strings.HasSuffix(s, "Z") {
			return "", errEdgeClock
		}
		at, err := time.Parse(time.RFC3339Nano, s)
		if err != nil {
			return "", errEdgeClock
		}
		return at.UTC().Format(time.RFC3339Nano), nil
	}
	if !original || len(raw) != 10 && len(raw) != 19 {
		return "", errEdgeClock
	}
	n, err := strconv.ParseInt(string(raw), 10, 64)
	if err != nil || n <= 0 {
		return "", errEdgeClock
	}
	if len(raw) == 10 {
		return time.Unix(n, 0).UTC().Format(time.RFC3339Nano), nil
	}
	return time.Unix(0, n).UTC().Format(time.RFC3339Nano), nil
}

func edgeIndex(index json.RawMessage, source, action string) (uint64, error) {
	i, err := strconv.ParseUint(string(index), 10, 16)
	if err != nil || strconv.FormatUint(i, 10) != string(index) || !ValidEdgeSource(source) || !ValidEdgeAction(action) {
		return 0, errEdgeData
	}
	return i, nil
}

// The CLI can refuse an obviously mixed export. A missing host or zone
// cannot prove ownership. No host, zone or corresponding digest leaves
// this invocation. The operator must select one service before preparing.
type firewallSelection struct {
	zone, host [32]byte
}

func sameEdgeLabel(previous *[32]byte, raw json.RawMessage) bool {
	if len(raw) == 0 || string(raw) == "null" || string(raw) == `""` {
		return true
	}
	label := strings.ToLower(strings.TrimSuffix(value(raw), "."))
	if label == "" || len(label) > 253 || strings.TrimSpace(label) != label {
		return false
	}
	next := sha256.Sum256([]byte(label))
	if *previous != ([32]byte{}) && *previous != next {
		return false
	}
	*previous = next
	return true
}

func (f *firewallSelection) prepare(raw fields) (map[string]any, string, error) {
	ray := value(raw["RayID"])
	if value(raw["Kind"]) != "firewall" || !rayToken.MatchString(ray) {
		return nil, "", errors.New("choose the zone firewall_events profile with Kind and a 16-digit hexadecimal RayID")
	}
	ts, err := edgeClock(raw["Datetime"], true)
	if err != nil {
		return nil, "", err
	}
	source, action := value(raw["Source"]), value(raw["Action"])
	index, err := edgeIndex(raw["MatchIndex"], source, action)
	if err != nil {
		return nil, "", err
	}
	if !sameEdgeLabel(&f.zone, raw["ZoneName"]) || !sameEdgeLabel(&f.host, raw["ClientRequestHost"]) {
		return nil, "", errors.New("choose one approved zone and host per Cloudflare export")
	}
	// A Ray ID is not globally unique. Bind a decision to its time,
	// product and place in the match chain. Retain no provider identifier
	// in the result. A changed action at that position is a conflict.
	key, _ := json.Marshal([]any{"firewall_events/1", strings.ToLower(ray), ts, source, index})
	sum := sha256.Sum256(key)
	id := hex.EncodeToString(sum[:])
	return map[string]any{"id": id, "ts": ts, "kind": "edge_decision", "edge_source": source, "action": action, "match_index": index}, id, nil
}

// The service boundary accepts only the prepared six-field shape. An
// edge observation is separate from HTTP requests and gateway controls.
func edgeRecord(raw fields, out map[string]any) (string, error) {
	id := value(raw["id"])
	ts, err := edgeClock(raw["ts"], false)
	if len(raw) != 6 || err != nil || value(raw["kind"]) != "edge_decision" || !edgeToken.MatchString(id) {
		return "", errors.New("use only the prepared Cloudflare decision fields and UTC timestamp")
	}
	source, action := value(raw["edge_source"]), value(raw["action"])
	index, err := edgeIndex(raw["match_index"], source, action)
	if err != nil {
		return "", err
	}
	out["kind"], out["ts"] = "edge_decision", ts
	out["action"], out["edge_source"], out["match_index"] = action, source, index
	return id, nil
}
