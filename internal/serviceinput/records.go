package serviceinput

import (
	"errors"
	"math"
	"regexp"
	"slices"
	"strconv"
)

var seconds = regexp.MustCompile(`^[0-9]{1,5}(\.[0-9]{1,3})?$`)

func httpRecord(b Binding, raw fields, out map[string]any) error {
	if raw["kind"] != nil {
		switch value(raw["kind"]) {
		case "deploy":
			if b.Format != "app" {
				return errors.New("deploy requires an application source")
			}
			out["kind"] = "deploy"
			return nil
		case "http", "http_request":
		default:
			return errors.New("expected an HTTP record")
		}
	}
	method := value(raw["method"])
	switch method {
	case "GET", "POST", "PUT", "DELETE", "PATCH", "OPTIONS", "HEAD", "CONNECT", "TRACE":
	default:
		return errors.New("expected a supported HTTP method")
	}
	route := value(raw["route"])
	if !slices.Contains(b.Routes, route) {
		return errors.New("route must match an allowed template")
	}
	status, err := strconv.Atoi(string(raw["status"]))
	if err != nil || status < 100 || status > 599 {
		return errors.New("expected integer HTTP status between 100 and 599")
	}
	out["kind"], out["method"], out["route"], out["status"] = "http_request", method, route, status
	if b.TrustedRequestID && raw["request_id"] != nil {
		id := value(raw["request_id"])
		if !identifier.MatchString(id) {
			return errors.New("expected a 32-character lowercase hexadecimal request_id from the trusted gateway")
		}
		out["request_id"] = id
	}
	if b.Format == "nginx" {
		duration := string(raw["request_time"])
		if !seconds.MatchString(duration) {
			return errors.New("expected request_time in seconds with up to three fractional digits")
		}
		elapsed, _ := strconv.ParseFloat(duration, 64)
		if elapsed > 86400 {
			return errors.New("request_time exceeds one day")
		}
		out["latency_ms"] = math.Round(elapsed * 1000)
		if raw["decision"] != nil {
			switch decision := value(raw["decision"]); decision {
			case "-":
			case "":
				if string(raw["decision"]) != `""` {
					return errors.New("expected a string for the Nginx decision")
				}
			case "PASSED", "DELAYED", "REJECTED", "DELAYED_DRY_RUN", "REJECTED_DRY_RUN":
				out["decision"] = decision
			default:
				return errors.New("expected an Nginx limit_req_status decision")
			}
		}
		return nil
	}
	ms, err := strconv.ParseFloat(string(raw["latency_ms"]), 64)
	if err != nil || ms < 0 || ms > 86400000 {
		return errors.New("expected numeric latency_ms between zero and one day")
	}
	out["latency_ms"] = ms
	if raw["auth"] != nil {
		return authRecord(raw, out)
	}
	return nil
}

func authRecord(raw fields, out map[string]any) error {
	switch auth := value(raw["auth"]); auth {
	case "denied", "success", "admin_success", "role_changed":
		out["auth"] = auth
		return nil
	default:
		return errors.New("expected an explicit auth outcome")
	}
}

func linuxRecord(raw fields, out map[string]any) error {
	kind := value(raw["kind"])
	out["kind"] = kind
	switch kind {
	case "service_start", "service_stop", "service_failed":
		unit := value(raw["unit"])
		if !serviceUnit.MatchString(unit) {
			return errors.New("expected a simple systemd unit ending in .service")
		}
		out["unit"] = unit
	case "process_start", "process_exit", "process_observed":
		process := value(raw["process"])
		if !executable.MatchString(process) {
			return errors.New("expected only a short executable name")
		}
		out["process"] = process
	case "login":
		return authRecord(raw, out)
	case "heartbeat", "shutdown":
	default:
		return errors.New("unsupported Linux service record kind")
	}
	return nil
}
