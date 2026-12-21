package readers

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"regexp"
	"strconv"
	"strings"
	"unicode"
)

type system struct {
	Provider      struct{ Name string }
	ProviderName  string
	EventID       json.Number
	EventRecordID json.Number
	Computer      string
	TimeCreated   struct{ SystemTime string }
	SystemTime    string
}

type windowsEvent struct {
	System    system
	EventData struct{ Image, ParentImage, ProcessGuid, ParentProcessGuid, User string }
}

type alert struct {
	ID        string
	Timestamp string
	Data      struct{ Win windowsEvent }
}

var (
	guid        = regexp.MustCompile(`(?i)^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)
	compactZone = regexp.MustCompile(`[+-][0-9]{4}$`)
)

func instance(s string) (string, error) {
	if strings.HasPrefix(s, "{") && strings.HasSuffix(s, "}") {
		s = s[1 : len(s)-1]
	}
	if !guid.MatchString(s) || s == "00000000-0000-0000-0000-000000000000" {
		return "", errors.New("expected a nonzero process GUID")
	}
	return strings.ToLower(s), nil
}

func validField(s string) bool {
	return len(s) <= 512 && strings.TrimSpace(s) != "" && strings.IndexFunc(s, unicode.IsControl) < 0
}

func windows(format, raw string) (record, error) {
	var win windowsEvent
	var ts, provider string
	e := record{"product": "windows", "kind": "process_start"}
	if format == "wazuh" {
		var a alert
		if json.Unmarshal([]byte(raw), &a) != nil || !validField(a.ID) || strings.ContainsAny(a.ID, `/\`) || a.ID == "." || a.ID == ".." {
			return nil, errors.New("expected a Wazuh alert object with a valid id")
		}
		win = a.Data.Win
		ts, provider = win.System.SystemTime, win.System.ProviderName
		observed := expandZone(a.Timestamp)
		if !validTime(observed) {
			return nil, errors.New("invalid alert timestamp")
		}
		e["observed"] = observed
		e["id"] = a.ID
	} else {
		var input struct {
			Event *windowsEvent
			windowsEvent
		}
		if json.Unmarshal([]byte(raw), &input) != nil {
			return nil, errors.New("invalid Sysmon event object")
		}
		win = input.windowsEvent
		if input.Event != nil {
			if win != (windowsEvent{}) {
				return nil, errors.New("ambiguous Event wrapper")
			}
			win = *input.Event
		}
		ts, provider = win.System.TimeCreated.SystemTime, win.System.Provider.Name
		id, err := strconv.ParseUint(win.System.EventRecordID.String(), 10, 64)
		if err != nil || id == 0 {
			return nil, errors.New("expected a positive EventRecordID")
		}
		e["id"] = fmt.Sprintf("sysmon-%x-%d", sha256.Sum256([]byte(win.System.Computer)), id)
	}
	if provider != "Microsoft-Windows-Sysmon" || win.System.EventID.String() != "1" {
		return nil, errors.New("only Microsoft-Windows-Sysmon Event ID 1 process creation is supported")
	}
	p := win.EventData
	timeKey, hostKey, imageKey := "System.TimeCreated.SystemTime", "System.Computer", "EventData.Image"
	procKey, parentKey := "EventData.ProcessGuid", "EventData.ParentProcessGuid"
	if format == "wazuh" {
		timeKey, hostKey, imageKey = "data.win.system.systemTime", "data.win.system.computer", "data.win.eventdata.image"
		procKey, parentKey = "data.win.eventdata.processGuid", "data.win.eventdata.parentProcessGuid"
	}
	if err := checkFields(
		fieldCheck{timeKey, validTime(ts)},
		fieldCheck{hostKey, validField(win.System.Computer)},
		fieldCheck{imageKey, validField(p.Image)},
		fieldCheck{"User", p.User == "" || validField(p.User)},
		fieldCheck{"ParentImage", p.ParentImage == "" || validField(p.ParentImage)},
	); err != nil {
		return nil, err
	}
	proc, err := instance(p.ProcessGuid)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", procKey, err)
	}
	e["ts"] = ts
	e["proc"] = proc
	e["user"] = p.User
	e["host"] = win.System.Computer
	e["Image"] = p.Image
	if p.ParentProcessGuid != "" {
		parent, err := instance(p.ParentProcessGuid)
		if err != nil {
			return nil, fmt.Errorf("%s: %w", parentKey, err)
		}
		e["parent"] = parent
	}
	if p.ParentImage != "" {
		e["ParentImage"] = p.ParentImage
	}
	return e, nil
}

func uniqueKeys(d *json.Decoder, depth int) error {
	if depth > 32 {
		return errors.New("too deep")
	}
	t, err := d.Token()
	if err != nil {
		return err
	}
	if t != json.Delim('{') && t != json.Delim('[') {
		return nil
	}
	keys := map[string]bool{}
	for d.More() {
		if t == json.Delim('{') {
			tok, err := d.Token()
			if err != nil {
				return err
			}
			key, ok := tok.(string)
			// Match encoding/json's simple Unicode case folding, including
			// non-ASCII variants such as the long s.
			key = strings.Map(func(r rune) rune {
				for {
					next := unicode.SimpleFold(r)
					if next <= r {
						return next
					}
					r = next
				}
			}, key)
			if !ok || keys[key] {
				return errors.New("ambiguous key")
			}
			keys[key] = true
		}
		if err := uniqueKeys(d, depth+1); err != nil {
			return err
		}
	}
	_, err = d.Token()
	return err
}
