package readers

import (
	"encoding/json"
	"errors"
	"strings"
)

// cloudtrail accepts one management event per line. A service name labels
// the logical observation source, not a physical device or network peer.
func cloudtrail(raw string) (record, error) {
	var c struct {
		EventID, EventCategory, EventTime, EventSource, EventName, AWSRegion string
		ManagementEvent                                                      *bool
		ReadOnly                                                             *bool
		UserIdentity                                                         struct{ Type, UserName, PrincipalID string }
		SourceIPAddress, ErrorCode                                           string
	}
	if json.Unmarshal([]byte(raw), &c) != nil || c.EventCategory != "Management" ||
		(c.ManagementEvent != nil && !*c.ManagementEvent) || !guid.MatchString(c.EventID) ||
		c.EventID == "00000000-0000-0000-0000-000000000000" || !validTime(c.EventTime) {
		return nil, errors.New("expected one CloudTrail Management record with an eventID UUID and eventTime")
	}
	user := c.UserIdentity.UserName
	if user == "" {
		user = c.UserIdentity.PrincipalID
	}
	if err := checkFields(
		fieldCheck{"eventSource", validField(c.EventSource)},
		fieldCheck{"eventName", validField(c.EventName)},
		fieldCheck{"awsRegion", validField(c.AWSRegion)},
		fieldCheck{"userIdentity.type", validField(c.UserIdentity.Type)},
		fieldCheck{"userIdentity.userName or principalId", user == "" || validField(user)},
		fieldCheck{"sourceIPAddress", c.SourceIPAddress == "" || validField(c.SourceIPAddress)},
		fieldCheck{"errorCode", c.ErrorCode == "" || validField(c.ErrorCode)},
	); err != nil {
		return nil, err
	}
	e := record{
		"id": strings.ToLower(c.EventID), "product": "aws", "kind": "cloud_management", "ts": c.EventTime,
		"host": c.EventSource, "user": user, "event_name": c.EventName, "region": c.AWSRegion, "identity_type": c.UserIdentity.Type,
	}
	if c.SourceIPAddress != "" {
		e["source_address"] = c.SourceIPAddress
	}
	if c.ReadOnly != nil {
		e["read_only"] = *c.ReadOnly
	}
	if c.ErrorCode != "" {
		e["error_code"] = c.ErrorCode
	}
	return e, nil
}
