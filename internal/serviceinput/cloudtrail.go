package serviceinput

import (
	"encoding/json"
	"errors"
	"regexp"
	"strconv"
	"strings"
)

var (
	trailVersion = regexp.MustCompile(`^1\.[0-9]{2}$`)
	trailID      = regexp.MustCompile(`^[0-9a-f]{8}-([0-9a-f]{4}-){3}[0-9a-f]{12}$`)
	trailSource  = regexp.MustCompile(`^[a-z0-9][a-z0-9-]{0,62}\.amazonaws\.com(\.cn)?$`)
	trailAction  = regexp.MustCompile(`^[A-Z][A-Za-z0-9]{0,127}$`)
	trailRegion  = regexp.MustCompile(`^[a-z]{2}(-[a-z0-9]{1,16}){1,3}-[0-9]{1,2}$`)
	principalID  = regexp.MustCompile(`^(AIDA|AROA)[A-Z0-9]{12,64}$`)
	resourceARN  = regexp.MustCompile(`^arn:aws(-cn|-us-gov)?:[a-z0-9-]+:[a-z0-9-]*:([0-9]{12})?:[!-~]+$`)
)

// The general-purpose CloudTrail reader preserves audit detail. Service
// evidence accepts a narrower subset and never serializes the input row,
// usernames, addresses, request objects or AWS session information.
func cloudRecord(b Binding, raw fields, out map[string]any) (string, error) {
	version := value(raw["eventVersion"])
	if !trailVersion.MatchString(version) {
		return "", errors.New("expected CloudTrail eventVersion 1.07 or later in 1.xx")
	}
	minor, _ := strconv.Atoi(version[2:])
	if minor < 7 || value(raw["eventCategory"]) != "Management" ||
		raw["managementEvent"] != nil && string(raw["managementEvent"]) != "true" {
		return "", errors.New("expected a CloudTrail Management event from version 1.07 or later")
	}
	id := strings.ToLower(value(raw["eventID"]))
	ts, err := timestamp(fields{"ts": raw["eventTime"]}, b.Format)
	action, source, region := value(raw["eventName"]), value(raw["eventSource"]), value(raw["awsRegion"])
	if err != nil || !trailID.MatchString(id) || id == "00000000-0000-0000-0000-000000000000" ||
		!trailAction.MatchString(action) || !trailSource.MatchString(source) || !trailRegion.MatchString(region) {
		return "", errors.New("check the CloudTrail UUID, event time, action, AWS service and region")
	}
	identity, err := readRow(raw["userIdentity"])
	if err != nil {
		return "", errors.New("expected a CloudTrail userIdentity object")
	}
	kind := value(identity["type"])
	switch kind {
	case "Root", "IAMUser", "AssumedRole", "Role", "FederatedUser", "Directory", "AWSAccount",
		"AWSService", "Unknown", "IdentityCenterUser", "SAMLUser", "WebIdentityUser":
	default:
		return "", errors.New("expected a supported CloudTrail identity type")
	}
	// AssumedRole principals include a session name after the colon. Group
	// only by a recognized IAM user or role ID, never by a person or session.
	principal, _, session := strings.Cut(value(identity["principalId"]), ":")
	if principalID.MatchString(principal) && (kind == "IAMUser" && !session && strings.HasPrefix(principal, "AIDA") ||
		(kind == "AssumedRole" || kind == "Role" && !session) && strings.HasPrefix(principal, "AROA")) {
		out["actor_ref"] = exportRef(b, "principal", principal)
	}
	if raw["resources"] != nil {
		var resources []json.RawMessage
		if raw["resources"][0] != '[' || json.Unmarshal(raw["resources"], &resources) != nil {
			return "", errors.New("expected a CloudTrail resources array")
		}
		if len(resources) == 1 {
			item, err := readRow(resources[0])
			if err != nil {
				return "", errors.New("expected a CloudTrail resource object")
			}
			if arn := value(item["ARN"]); resourceARN.MatchString(arn) {
				out["resource_ref"] = exportRef(b, "resource", arn)
			}
		}
	}
	if raw["readOnly"] != nil {
		v := string(raw["readOnly"])
		if v != "true" && v != "false" {
			return "", errors.New("expected a Boolean readOnly flag")
		}
		out["read_only"] = v == "true"
	}
	out["outcome"] = "unconfirmed"
	if raw["errorCode"] != nil {
		if strings.TrimSpace(value(raw["errorCode"])) == "" {
			return "", errors.New("expected a nonempty CloudTrail error code")
		}
		out["outcome"] = "error_reported"
	}
	out["ts"], out["kind"], out["action"] = ts, "cloud_management", action
	out["cloud_service"], out["region"], out["identity_type"] = source, region, kind
	return id, nil
}
