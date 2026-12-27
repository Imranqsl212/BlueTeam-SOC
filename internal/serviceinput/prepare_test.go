package serviceinput_test

import (
	"bytes"
	"compress/gzip"
	"encoding/json"
	"strings"
	"testing"

	"bluesoc/internal/serviceinput"
)

const reviewRefs = `{
  "principal_ids":["AROATEST0000000000001","AIDATEST0000000000002"],
  "resource_arns":["arn:aws:iam::000000000000:role/example"]
}`

func compressed(t *testing.T, data string) []byte {
	t.Helper()
	var result bytes.Buffer
	zip := gzip.NewWriter(&result)
	zip.Name = "OMIT.json"
	if _, err := zip.Write([]byte(data)); err != nil {
		t.Fatal(err)
	}
	if err := zip.Close(); err != nil {
		t.Fatal(err)
	}
	return result.Bytes()
}

func prepared(t *testing.T, format string, input, refs []byte) (serviceinput.ExportReview, []string) {
	t.Helper()
	source, list := bytes.Clone(input), bytes.Clone(refs)
	review, data, err := serviceinput.PrepareExport(format, input, refs)
	if err != nil || review.Format != format || review.Bytes != len(data) || len(review.ReviewSHA256) != 64 ||
		!bytes.Equal(source, input) || !bytes.Equal(list, refs) || !bytes.HasSuffix(data, []byte("\n")) {
		t.Fatal("invalid review or changed input", review, err)
	}
	summary, _ := json.Marshal(review)
	for _, name := range []string{container, "OMIT", "example", "iam.amazonaws.com", "AROATEST", "arn:aws", "07f46df8"} {
		if bytes.Contains(summary, []byte(name)) {
			t.Fatal("review disclosed a value")
		}
	}
	lines := strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	if review.Rows != len(lines) || bytes.Contains(data, []byte("OMIT")) {
		t.Fatal("unapproved input in prepared file or wrong count")
	}
	for _, line := range lines {
		cleaned(t, binding(format), line)
	}
	return review, lines
}

func TestPrepareDockerExport(t *testing.T) {
	input := rows(t, "docker")
	input[0] = strings.Replace(input[0], `"ID"`, `"Attributes":{"name":"OMIT","image":"OMIT"},"ID"`, 1)
	input[1] = strings.Replace(input[1], `\"info\"`, `\"INFO\",\"message\":\"OMIT\"`, 1)
	input[2] = strings.Replace(input[2], `"exitCode"`, `"name":"OMIT","exitCode"`, 1)
	input = append(input, strings.Replace(input[0], "123456789", "123456790", 1), input[0])
	review, lines := prepared(t, "docker", []byte(strings.Join(input, "\r\n")+"\r\n"), nil)
	if review.Envelope || review.Gzip || review.Repeated != 1 || review.Kinds["container_start"] != 4 ||
		review.Kinds["container_die"] != 1 || review.Kinds["container_log"] != 1 || review.Kinds["container_restart"] != 1 {
		t.Fatal("wrong counts", review)
	}
	if !strings.Contains(lines[0], `"timeNano":1773140409123456789`) ||
		!strings.Contains(lines[5], `"timeNano":1773140409123456790`) ||
		!strings.Contains(lines[1], `"log":"{\"level\":\"info\"}"`) {
		t.Fatal("lost nanoseconds or log level")
	}
	for i, line := range lines {
		b := binding("docker")
		if !bytes.Equal(cleaned(t, b, line), cleaned(t, b, input[i])) {
			t.Fatalf("changed the Docker observation at row %d", i+1)
		}
	}
}

func TestPrepareCloudTrailExport(t *testing.T) {
	input := rows(t, "cloudtrail")
	input[0] = strings.Replace(input[0], `"type"`, `"userName":"OMIT","type"`, 1)
	input[1] = strings.Replace(input[1], `"readOnly"`, `"requestParameters":{"note":"OMIT"},"readOnly"`, 1)
	input[2] = strings.Replace(input[2], `"ValidationError"`, `"OMIT"`, 1)
	raw := []byte(strings.Join(input, "\n"))
	review, lines := prepared(t, "cloudtrail", raw, nil)
	if review.WithARN+review.WithPrincipal+review.Ambiguous != 0 || review.OmittedResource != 3 || review.OmittedPrincipal != 3 ||
		review.Writes != 2 || review.ReportedErrors != 1 || !strings.Contains(lines[2], `"errorCode":"ErrorReported"`) {
		t.Fatal("unexpected minimum profile", review)
	}
	for _, line := range lines {
		if strings.Contains(line, "principalId") || strings.Contains(line, "resources") ||
			strings.Contains(line, "example") || strings.Contains(line, "arn:") {
			t.Fatal("reference present without permission")
		}
	}
	// A formatted Records wrapper and its compressed copy keep the same
	// order, identity and meaning as the original approved local rows.
	wrapper := "{\n  \"Records\": [\n" + strings.Join(input, ",\n") + "\n  ]\n}"
	seen := map[string]bool{}
	for i, data := range [][]byte{raw, []byte(wrapper), compressed(t, wrapper)} {
		review, lines := prepared(t, "cloudtrail", data, []byte(reviewRefs))
		if review.Envelope != (i > 0) || review.Gzip != (i > 1) || review.Rows != 3 || review.WithPrincipal != 3 ||
			review.WithARN != 3 || review.Ambiguous+review.OmittedResource+review.OmittedPrincipal != 0 ||
			seen[review.ReviewSHA256] {
			t.Fatal("review did not reflect wrapper, approved fields or changed input", review)
		}
		seen[review.ReviewSHA256] = true
		for n, line := range lines {
			b := binding("cloudtrail")
			if strings.Contains(line, ":example") || strings.Contains(line, ":review") ||
				!bytes.Equal(cleaned(t, b, line), cleaned(t, b, input[n])) {
				t.Fatalf("session survived or approved observation changed at row %d", n+1)
			}
		}
	}
}

func TestPrepareCloudTrailExactReferences(t *testing.T) {
	line := rows(t, "cloudtrail")[0]
	ambiguous := strings.Replace(line, `"resources":[`, `"resources":[{"ARN":"arn:aws:iam::000000000000:role/other"},`, 1)
	unmatched := strings.ReplaceAll(strings.Replace(line, "role/example", "role/example2", 1), "AROATEST", "AROADEMO")
	for _, tt := range []struct {
		line                    string
		kept, omitted, multiple int
	}{
		{ambiguous, 1, 0, 1}, {unmatched, 0, 1, 0},
	} {
		review, lines := prepared(t, "cloudtrail", []byte(tt.line), []byte(reviewRefs))
		if review.WithARN != 0 || review.WithPrincipal != tt.kept || review.Ambiguous != tt.multiple ||
			review.OmittedResource != tt.omitted || strings.Contains(lines[0], "resources") || strings.Contains(lines[0], ":example") {
			t.Fatal("ambiguous resource or unapproved identifier retained", review)
		}
	}
}

func TestPrepareExportRejectsWholeFile(t *testing.T) {
	docker, cloud := rows(t, "docker"), rows(t, "cloudtrail")
	first := cloud[0]
	valid := compressed(t, first)
	corrupt := bytes.Clone(valid)
	corrupt[len(corrupt)-1] ^= 1
	for i, tt := range []struct {
		format     string
		data, refs []byte
	}{
		{"nginx", []byte(first), nil},
		{"docker", []byte(docker[0]), []byte(reviewRefs)},
		{"docker", []byte(docker[0] + "\n" + strings.Replace(docker[1], "info", "OMIT", 1)), nil},
		{"docker", []byte(strings.Replace(docker[0], `"ID":`, `"id":"OMIT","ID":`, 1)), nil},
		{"docker", []byte(strings.Replace(docker[0], "1773140409123456789", "1.773140409e18", 1)), nil},
		{"docker", []byte(docker[2] + "\n" + strings.Replace(docker[2], `"7"`, `"0"`, 1)), nil},
		{"cloudtrail", []byte(first + "\n" + strings.Replace(first, "UpdateRole", "GetRole", 1)), nil},
		{"cloudtrail", []byte(first + "\n\n"), nil},
		{"cloudtrail", []byte(`{"Records":[]}`), nil},
		{"cloudtrail", []byte(`{"Records":[` + first + `],"Records":[]}`), nil},
		{"cloudtrail", []byte(`{"Records":[` + first + `]} {}`), nil},
		{"cloudtrail", []byte(`{"Records":[` + first + `,{"OMIT":1}]}`), nil},
		{"cloudtrail", []byte(`{"Records":[` + strings.Replace(first, "Management", "Data", 1) + `]}`), nil},
		{"cloudtrail", []byte(first), []byte(`{"principal_ids":["AROATEST0000000000001:OMIT"]}`)},
		{"cloudtrail", []byte(first), []byte(`{"resource_arns":["arn:aws:iam::000000000000:role/*"]}`)},
		{"cloudtrail", []byte(first), []byte(`{"principal_ids":["AROATEST0000000000001","AROATEST0000000000001"]}`)},
		{"cloudtrail", []byte(first), []byte(`{"unexpected":"OMIT"}`)},
		{"cloudtrail", []byte(first), []byte{}},
		{"cloudtrail", append([]byte(first), 0xff), nil},
		{"cloudtrail", valid[:len(valid)-1], nil},
		{"cloudtrail", corrupt, nil},
		{"cloudtrail", append(bytes.Clone(valid), valid...), nil},
		{"cloudtrail", append(bytes.Clone(valid), ' '), nil},
		{"cloudtrail", compressed(t, strings.Repeat(" ", 8<<20)+first), nil},
		{"cloudtrail", []byte(strings.Repeat(" ", serviceinput.MaxRowBytes) + first), nil},
		{"cloudtrail", []byte(strings.Repeat(" ", serviceinput.MaxExportBytes) + first), nil},
		{"cloudtrail", []byte(strings.Repeat(first+"\n", 501)), nil},
	} {
		review, result, err := serviceinput.PrepareExport(tt.format, tt.data, tt.refs)
		if err == nil || result != nil || review.Rows != 0 || review.ReviewSHA256 != "" ||
			strings.Contains(err.Error(), "OMIT") || strings.Contains(err.Error(), "AROATEST") {
			t.Errorf("case %d returned partial output or disclosed input", i)
		}
	}
	review, _ := prepared(t, "cloudtrail", []byte(strings.Repeat(first+"\n", 500)), nil)
	if review.Rows != 500 || review.Repeated != 499 {
		t.Fatal("silent truncation or deduplication")
	}
}
