package serviceinput

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
	"time"
)

// Export references can link two files for the same registered resource.
// Scoping excludes the input name but includes the service and resource.
// A digest is a pseudonym. Only authorized operators may view it.
func exportRef(b Binding, kind, id string) string {
	scope, _ := json.Marshal([]string{"export/1", b.Workspace, b.Service, b.Environment, b.Host, kind, id})
	digest := sha256.Sum256(scope)
	return hex.EncodeToString(digest[:16])
}

var containerID = regexp.MustCompile("^[0-9a-f]{64}$")

func dockerRecord(b Binding, raw fields, out map[string]any) (string, error) {
	if raw["log"] != nil || raw["stream"] != nil {
		if raw["Type"] != nil || raw["Action"] != nil || raw["Actor"] != nil || raw["timeNano"] != nil {
			return "", errors.New("separate Docker event and log records")
		}
		return "", dockerLog(b, raw, out)
	}
	action := value(raw["Action"])
	switch action {
	case "create", "start", "restart", "stop", "die", "destroy":
	default:
		return "", errors.New("expected a Docker lifecycle action")
	}
	actor, err := readRow(raw["Actor"])
	id := value(actor["ID"])
	// Older engines also send status and id. The latter identifies a
	// container, so it cannot identify a single event in its lifecycle.
	if err != nil || value(raw["Type"]) != "container" || !containerID.MatchString(id) ||
		raw["status"] != nil && value(raw["status"]) != action ||
		raw["id"] != nil && value(raw["id"]) != id {
		return "", errors.New("expected a matching container event and full Actor.ID")
	}
	ns, err := strconv.ParseInt(string(raw["timeNano"]), 10, 64)
	if err != nil || ns <= 0 || raw["time"] != nil && string(raw["time"]) != strconv.FormatInt(ns/1e9, 10) {
		return "", errors.New("expected positive Unix timeNano and matching time in seconds")
	}
	if action == "die" && actor["Attributes"] != nil && string(actor["Attributes"]) != "null" {
		attrs, err := readRow(actor["Attributes"])
		if err != nil {
			return "", errors.New("expected a small Docker Attributes object")
		}
		if attrs["exitCode"] != nil {
			code, err := strconv.ParseUint(value(attrs["exitCode"]), 10, 8)
			if err != nil {
				return "", errors.New("expected an exitCode string from 0 through 255")
			}
			out["exit_code"] = code
		}
	}
	ref := exportRef(b, "container", id)
	out["ts"] = time.Unix(0, ns).UTC().Format(time.RFC3339Nano)
	out["kind"], out["action"], out["container_ref"] = "container_"+action, action, ref
	return ref + ":" + action + ":" + string(raw["timeNano"]), nil
}

func dockerLog(b Binding, raw fields, out map[string]any) error {
	ts, err := timestamp(fields{"ts": raw["time"]}, b.Format)
	stream := value(raw["stream"])
	var log string
	if err != nil || stream != "stdout" && stream != "stderr" ||
		len(raw["log"]) == 0 || raw["log"][0] != '"' || json.Unmarshal(raw["log"], &log) != nil {
		return errors.New("expected Docker log text, stdout or stderr and RFC3339 time")
	}
	if raw["container_id"] != nil {
		id := value(raw["container_id"])
		if !containerID.MatchString(id) {
			return errors.New("expected the full container_id on an enriched log")
		}
		out["container_ref"] = exportRef(b, "container", id)
	}
	out["ts"], out["kind"], out["action"], out["stream"] = ts, "container_log", "log", stream
	// Never persist, hash or infer outcomes from arbitrary log text.
	if entry, err := readRow(bytes.TrimSpace([]byte(log))); err == nil {
		switch level := strings.ToLower(value(entry["level"])); level {
		case "debug", "info", "warn", "error", "fatal":
			out["level"] = level
		}
	}
	return nil
}
