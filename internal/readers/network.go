package readers

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"net/netip"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Both profiles describe observations at a sensor. Addresses and flow IDs
// are attributes only. They are never used as process or host identities.
func network(product, sensor, ts, protocol, src, dst string, srcPort, dstPort uint16) (record, error) {
	if sensor == "" {
		sensor = "observer:" + product
	}
	hostKey, timeKey := "host", "timestamp"
	srcKey, dstKey, srcPortKey, dstPortKey := "src_ip", "dest_ip", "src_port", "dest_port"
	if product == "zeek" {
		hostKey, timeKey = "sensor", "ts"
		srcKey, dstKey, srcPortKey, dstPortKey = "id.orig_h", "id.resp_h", "id.orig_p", "id.resp_p"
	}
	a, errA := netip.ParseAddr(src)
	b, errB := netip.ParseAddr(dst)
	if err := checkFields(
		fieldCheck{hostKey, validField(sensor)},
		fieldCheck{timeKey, validTime(ts)},
		fieldCheck{srcKey, errA == nil && a.Zone() == ""},
		fieldCheck{dstKey, errB == nil && b.Zone() == ""},
		fieldCheck{srcPortKey, srcPort > 0},
		fieldCheck{dstPortKey, dstPort > 0},
	); err != nil {
		return nil, err
	}
	proto := strings.ToLower(protocol)
	if proto != "tcp" && proto != "udp" {
		return nil, errors.New("proto must be TCP or UDP")
	}
	return record{
		"product": product, "host": sensor, "ts": ts, "user": "", "proto": proto,
		"src_ip": a.String(), "dst_ip": b.String(), "src_port": srcPort, "dst_port": dstPort,
	}, nil
}

var (
	epoch   = regexp.MustCompile(`^[0-9]{1,12}(\.[0-9]{1,9})?$`)
	zeekUID = regexp.MustCompile(`^[A-Za-z0-9_-]{1,128}$`)
)

func zeek(raw string) (record, error) {
	var z struct {
		TS        json.RawMessage `json:"ts"`
		UID       string          `json:"uid"`
		Sensor    string          `json:"sensor"`
		Proto     string          `json:"proto"`
		Orig      string          `json:"id.orig_h"`
		Resp      string          `json:"id.resp_h"`
		OrigPort  uint16          `json:"id.orig_p"`
		RespPort  uint16          `json:"id.resp_p"`
		State     string          `json:"conn_state"`
		OrigBytes *uint64         `json:"orig_bytes"`
		RespBytes *uint64         `json:"resp_bytes"`
		Service   string          `json:"service"`
	}
	if json.Unmarshal([]byte(raw), &z) != nil {
		return nil, errors.New("expected a Zeek conn object")
	}
	if err := checkFields(
		fieldCheck{"uid", zeekUID.MatchString(z.UID)},
		fieldCheck{"conn_state", validField(z.State)},
		fieldCheck{"service", z.Service == "" || validField(z.Service)},
		fieldCheck{"ts (decimal Unix seconds)", epoch.Match(z.TS)},
	); err != nil {
		return nil, err
	}
	// Parse decimal seconds directly. float64 loses sub-microsecond precision.
	whole, frac, _ := strings.Cut(string(z.TS), ".")
	sec, _ := strconv.ParseInt(whole, 10, 64)
	nano, _ := strconv.ParseInt((frac + "000000000")[:9], 10, 64)
	ts := time.Unix(sec, nano).UTC().Format(time.RFC3339Nano)
	e, err := network("zeek", z.Sensor, ts, z.Proto, z.Orig, z.Resp, z.OrigPort, z.RespPort)
	if err != nil {
		return nil, err
	}
	e["kind"] = "network_connection"
	e["id"] = z.UID
	e["conn_state"] = z.State
	if z.Service != "" {
		e["service"] = z.Service
	}
	if z.OrigBytes != nil {
		e["orig_bytes"] = *z.OrigBytes
	}
	if z.RespBytes != nil {
		e["resp_bytes"] = *z.RespBytes
	}
	return e, nil
}

func suricata(raw string) (record, error) {
	var s struct {
		Timestamp string  `json:"timestamp"`
		EventType string  `json:"event_type"`
		Host      string  `json:"host"`
		FlowID    *uint64 `json:"flow_id"`
		Proto     string  `json:"proto"`
		Src       string  `json:"src_ip"`
		Dst       string  `json:"dest_ip"`
		SrcPort   uint16  `json:"src_port"`
		DstPort   uint16  `json:"dest_port"`
		Alert     struct {
			ID        uint32 `json:"signature_id"`
			Signature string `json:"signature"`
			Severity  uint8  `json:"severity"`
			Action    string `json:"action"`
		} `json:"alert"`
	}
	if json.Unmarshal([]byte(raw), &s) != nil || s.EventType != "alert" {
		return nil, errors.New("expected a Suricata EVE object with event_type alert")
	}
	if err := checkFields(
		fieldCheck{"flow_id", s.FlowID != nil},
		fieldCheck{"alert.signature_id", s.Alert.ID != 0},
		fieldCheck{"alert.severity", s.Alert.Severity != 0},
		fieldCheck{"alert.signature", validField(s.Alert.Signature)},
		fieldCheck{"alert.action", validField(s.Alert.Action)},
	); err != nil {
		return nil, err
	}
	e, err := network("suricata", s.Host, expandZone(s.Timestamp), s.Proto, s.Src, s.Dst, s.SrcPort, s.DstPort)
	if err != nil {
		return nil, err
	}
	e["kind"] = "network_alert"
	e["id"] = fmt.Sprintf("suricata-%x", sha256.Sum256([]byte(raw)))
	e["flow_id"] = strconv.FormatUint(*s.FlowID, 10)
	e["signature_id"] = s.Alert.ID
	e["signature"] = s.Alert.Signature
	e["severity"] = s.Alert.Severity
	e["action"] = s.Alert.Action
	return e, nil
}
