package serviceinput

import (
	"bytes"
	"compress/gzip"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	// MaxExportBytes limits a selected file before any decompression.
	MaxExportBytes   = 4 << 20
	maxExpandedBytes = 8 << 20
	maxPreparedRows  = 500
	maxPreparedBytes = 1 << 20
)

// ExportReview is safe to print locally. Never put input fields, object keys,
// session names, file paths or raw errors in this report.
type ExportReview struct {
	Format           string         `json:"format"`
	Gzip             bool           `json:"gzip"`
	Envelope         bool           `json:"records_envelope"`
	Rows             int            `json:"rows"`
	Repeated         int            `json:"repeated_rows"`
	Bytes            int            `json:"jsonl_bytes"`
	Kinds            map[string]int `json:"kinds"`
	EdgeActions      map[string]int `json:"edge_actions,omitempty"`
	Writes           int            `json:"write_requests"`
	ReportedErrors   int            `json:"reported_errors"`
	WithPrincipal    int            `json:"with_principal_id"`
	OmittedPrincipal int            `json:"principal_id_omitted"`
	WithARN          int            `json:"with_resource_arn"`
	OmittedResource  int            `json:"single_resource_omitted"`
	Ambiguous        int            `json:"multiple_resources_omitted"`
	ReviewSHA256     string         `json:"review_sha256"`
}

type approvedRefs struct {
	principals, resources map[string]bool
}

// Match the narrower alphabet accepted by the interactive import. The
// operator, not this pattern, decides which resource names may leave the file.
var reviewedARN = regexp.MustCompile(`^arn:aws(-cn|-us-gov)?:[a-z0-9-]+:[a-z0-9-]*:([0-9]{12})?:[A-Za-z0-9:._/-]{1,512}$`)

func readRefs(data []byte) (approvedRefs, error) {
	var approved approvedRefs
	if data == nil {
		return approved, nil
	}
	bad := errors.New("check the private refs file, expected 1–64 distinct approved principal_ids or resource_arns")
	var flat bytes.Buffer
	if len(data) > MaxRowBytes || json.Compact(&flat, data) != nil {
		return approved, bad
	}
	values, err := readRow(flat.Bytes())
	if err != nil || len(values) == 0 {
		return approved, bad
	}
	approved = approvedRefs{map[string]bool{}, map[string]bool{}}
	for k, v := range values {
		var ids []string
		if json.Unmarshal(v, &ids) != nil || len(ids) == 0 || len(ids) > 64 {
			return approved, bad
		}
		for _, id := range ids {
			switch {
			case k == "principal_ids" && principalID.MatchString(id) && !approved.principals[id]:
				approved.principals[id] = true
			case k == "resource_arns" && reviewedARN.MatchString(id) && !approved.resources[id]:
				// Use the same encoded-string bound as the service reader.
				encoded, _ := json.Marshal(id)
				if value(encoded) != id {
					return approved, bad
				}
				approved.resources[id] = true
			default:
				return approved, bad
			}
		}
	}
	return approved, nil
}

// PrepareExport reduces a reviewed offline file to the narrower manual
// import contract. It does not create a source, open a store or contact a
// producer. A single bad row invalidates the entire result.
func PrepareExport(format string, input, refs []byte) (ExportReview, []byte, error) {
	var none ExportReview
	if (format != "cloudtrail" && format != "docker" && format != "cloudflare") || format != "cloudtrail" && refs != nil {
		return none, nil, errors.New("choose docker, cloudtrail or cloudflare, refs apply only to cloudtrail")
	}
	if len(input) == 0 || len(input) > MaxExportBytes {
		return none, nil, errors.New("select a nonempty offline export up to 4 MiB")
	}
	approved, err := readRefs(refs)
	if err != nil {
		return none, nil, err
	}
	review := ExportReview{Format: format, Kinds: map[string]int{}}
	var firewall firewallSelection
	if format == "cloudflare" {
		review.EdgeActions = map[string]int{}
	}
	data := input
	if (format == "cloudtrail" || format == "cloudflare") && bytes.HasPrefix(data, []byte{0x1f, 0x8b}) {
		data, err = expandExport(data)
		if err != nil {
			return none, nil, err
		}
		review.Gzip = true
	}
	if !utf8.Valid(data) {
		return none, nil, errors.New("expected UTF-8 input")
	}
	var result bytes.Buffer
	seen := map[string][32]byte{}
	add := func(line []byte) error {
		if review.Rows == maxPreparedRows {
			return errors.New("select at most 500 records per file")
		}
		raw, err := readRow(line)
		if err != nil {
			return fmt.Errorf("record %d: %w", review.Rows+1, err)
		}
		var row map[string]any
		var id string
		switch format {
		case "docker":
			row, id, err = review.docker(raw)
		case "cloudflare":
			row, id, err = firewall.prepare(raw)
			if err == nil {
				review.Kinds["edge_decision"]++
				review.EdgeActions[value(raw["Action"])]++
			}
		case "cloudtrail":
			row, id, err = review.cloud(raw, approved)
		}
		if err != nil {
			return fmt.Errorf("record %d: %w", review.Rows+1, err)
		}
		encoded, err := json.Marshal(row)
		if err != nil || len(encoded) > MaxRowBytes || result.Len()+len(encoded)+1 > maxPreparedBytes {
			return errors.New("select a smaller export, the prepared JSONL must fit in 1 MiB")
		}
		// Logs have no external ID. Their reduced fields identify a replay.
		sum := sha256.Sum256(encoded)
		if id == "" {
			id = string(sum[:])
		}
		if old, ok := seen[id]; ok {
			if old != sum {
				return fmt.Errorf("record %d conflicts with an earlier event ID", review.Rows+1)
			}
			review.Repeated++
		}
		seen[id] = sum
		result.Write(encoded)
		result.WriteByte('\n')
		review.Rows++
		return nil
	}
	if format == "cloudtrail" {
		if review.Envelope, err = recordsEnvelope(data, add); err != nil {
			return none, nil, err
		}
	}
	if !review.Envelope {
		for line := range bytes.Lines(data) {
			line = bytes.TrimSuffix(line, []byte("\n"))
			line = bytes.TrimSuffix(line, []byte("\r"))
			if err = add(line); err != nil {
				return none, nil, err
			}
		}
	}
	if review.Rows == 0 {
		return none, nil, errors.New("select at least one supported record")
	}
	review.Bytes = result.Len()
	// Bind even discarded input fields and gzip headers to the approval.
	// Fixed-width hashes keep the components separate.
	token := fmt.Sprintf("prepare-export/1/%s/%x/%x/%x", format, sha256.Sum256(input), sha256.Sum256(refs), sha256.Sum256(result.Bytes()))
	review.ReviewSHA256 = fmt.Sprintf("%x", sha256.Sum256([]byte(token)))
	return review, result.Bytes(), nil
}

func expandExport(data []byte) ([]byte, error) {
	bad := errors.New("expected a single complete gzip member expanding to at most 8 MiB")
	src := bytes.NewReader(data)
	g, err := gzip.NewReader(src)
	if err != nil {
		return nil, bad
	}
	g.Multistream(false)
	clear, err := io.ReadAll(io.LimitReader(g, maxExpandedBytes+1))
	if g.Close() != nil || err != nil || src.Len() != 0 || len(clear) > maxExpandedBytes {
		return nil, bad
	}
	return clear, nil
}

// Stream the array one record at a time. Reject extra siblings, repeated
// wrappers and trailing data. JSONL goes through the same per-row reducer.
func recordsEnvelope(data []byte, add func([]byte) error) (bool, error) {
	d := json.NewDecoder(bytes.NewReader(data))
	take := func(want any) bool {
		token, err := d.Token()
		return err == nil && token == want
	}
	if !take(json.Delim('{')) || !d.More() || !take("Records") {
		return false, nil
	}
	bad := errors.New("expected only a CloudTrail Records array of objects up to 64 KiB each")
	if !take(json.Delim('[')) {
		return true, bad
	}
	for d.More() {
		var row json.RawMessage
		var compact bytes.Buffer
		if d.Decode(&row) != nil || len(row) > MaxRowBytes || json.Compact(&compact, row) != nil {
			return true, bad
		}
		if err := add(compact.Bytes()); err != nil {
			return true, err
		}
	}
	if !take(json.Delim(']')) || !take(json.Delim('}')) {
		return true, bad
	}
	if _, err := d.Token(); err != io.EOF {
		return true, bad
	}
	return true, nil
}

func (r *ExportReview) docker(raw fields) (map[string]any, string, error) {
	out := map[string]any{}
	id, err := dockerRecord(Binding{Format: "docker"}, raw, out)
	if err != nil {
		return nil, "", err
	}
	kind, ok := out["kind"].(string)
	if !ok {
		return nil, "", errors.New("expected a supported Docker observation")
	}
	r.Kinds[kind]++
	if kind == "container_log" {
		level, ok := out["level"].(string)
		if !ok {
			return nil, "", errors.New("expected a structured Docker log with a recognized JSON level")
		}
		row := map[string]any{"time": out["ts"], "stream": out["stream"], "log": `{"level":"` + level + `"}`}
		if raw["container_id"] != nil {
			row["container_id"] = value(raw["container_id"])
		}
		return row, id, nil
	}
	actor, _ := readRow(raw["Actor"])
	item := map[string]any{"ID": value(actor["ID"])}
	if code, ok := out["exit_code"].(uint64); ok {
		item["Attributes"] = map[string]string{"exitCode": strconv.FormatUint(code, 10)}
	}
	// Retain the original validated integer token. Converting it to a
	// floating-point number collapses adjacent lifecycle observations.
	return map[string]any{"Type": "container", "Action": out["action"], "Actor": item, "timeNano": raw["timeNano"]}, id, nil
}

func (r *ExportReview) cloud(raw fields, approved approvedRefs) (map[string]any, string, error) {
	if raw["Records"] != nil {
		return nil, "", errors.New("separate a Records envelope from JSONL")
	}
	out := map[string]any{}
	id, err := cloudRecord(Binding{Format: "cloudtrail"}, raw, out)
	if err != nil {
		return nil, "", err
	}
	r.Kinds["cloud_management"]++
	actor := map[string]any{"type": out["identity_type"]}
	row := map[string]any{
		"eventVersion": value(raw["eventVersion"]), "eventID": id, "eventCategory": "Management", "eventTime": out["ts"],
		"eventName": out["action"], "eventSource": out["cloud_service"], "awsRegion": out["region"], "userIdentity": actor,
	}
	if flag, ok := out["read_only"].(bool); ok {
		row["readOnly"] = flag
		if !flag {
			r.Writes++
		}
	}
	if out["outcome"] == "error_reported" {
		// Only the presence of a top-level error is evidence in this reader.
		row["errorCode"] = "ErrorReported"
		r.ReportedErrors++
	}
	identity, _ := readRow(raw["userIdentity"])
	if identity["principalId"] != nil {
		principal, _, _ := strings.Cut(value(identity["principalId"]), ":")
		if out["actor_ref"] != nil && approved.principals[principal] {
			actor["principalId"] = principal
			r.WithPrincipal++
		} else {
			r.OmittedPrincipal++
		}
	}
	if raw["resources"] != nil {
		var resources []json.RawMessage
		// cloudRecord already checked this array and any single item.
		_ = json.Unmarshal(raw["resources"], &resources)
		if len(resources) > 1 {
			r.Ambiguous++
		} else if len(resources) == 1 {
			item, _ := readRow(resources[0])
			arn := value(item["ARN"])
			if out["resource_ref"] != nil && approved.resources[arn] {
				row["resources"] = []map[string]string{{"ARN": arn}}
				r.WithARN++
			} else {
				r.OmittedResource++
			}
		}
	}
	return row, id, nil
}
