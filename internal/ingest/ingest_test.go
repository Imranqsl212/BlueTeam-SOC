package ingest

import (
	"crypto/sha256"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"time"

	"bluesoc/internal/model"
)

var scope = Settings{Workspace: "sandbox", Source: "machine", Host: "host", Product: "windows", User: "analyst"}
var now = time.Date(2026, 1, 1, 2, 3, 4, 0, time.FixedZone("local", 6*3600))

const row = `{"ts":"2026-03-10T09:00:00.123456789+03:00","kind":"login"}`

func TestReplay(t *testing.T) {
	originals := map[[3]string][]byte{}
	put := func(e model.Event, b []byte) (string, error) {
		key := [3]string{e.Workspace, e.Source, e.ID}
		old, exists := originals[key]
		if exists {
			if string(old) == string(b) {
				return "duplicate", nil
			}
			return "conflict", nil
		}
		originals[key] = b
		return "accepted", nil
	}
	read := func(in string, s Settings) Summary {
		t.Helper()
		summary, err := Read(strings.NewReader(in), s, now, put)
		if err != nil {
			t.Fatal(err)
		}
		return summary
	}
	var rows []string
	for i := 1; i <= 8; i++ {
		rows = append(rows, fmt.Sprintf(`{"id":"evt-%d",%s`, i, row[1:]))
	}
	if s := read(strings.Join(rows, "\r\n")+"\r\n", scope); s.Accepted != 8 || len(s.Issues) > 0 {
		t.Fatal(s)
	}
	rows[2], rows[7] = rows[7], rows[2]
	retry := strings.Join(rows, "\n")
	if s := read(retry, scope); s.Duplicates != 8 || s.Accepted != 0 {
		t.Fatal(s)
	}
	// Byte-level change even with equivalent JSON.
	s := read(retry+"\n{}bad\n"+rows[0]+" ", scope)
	if s.Invalid != 1 || s.Conflicts != 1 || s.Duplicates != 8 || len(s.Issues) != 2 || s.Issues[0].Line != 9 || s.Issues[1].Line != 10 {
		t.Fatal(s)
	}
	if len(originals) != 8 || string(originals[[3]string{scope.Workspace, scope.Source, "evt-1"}]) != rows[0] {
		t.Fatal("original changed")
	}
	other := scope
	other.Source = "second"
	if s := read(retry, other); s.Accepted != 8 {
		t.Fatal(s)
	}
	other.Workspace = "other"
	if s := read(retry, other); s.Accepted != 8 {
		t.Fatal(s)
	}
}

func TestNormalization(t *testing.T) {
	extra := `{"host":"second","user":null,"product":"other","proc":"p2","parent":"p1","Image":"C:\\Lab\\App.exe","observed":"2026-03-10T06:00:00.300Z","meta":[null,true,9007199254740993],` + row[1:]
	var got []model.Event
	report, err := Read(strings.NewReader(extra+"\n"+row+"\n"+extra), scope, now, func(e model.Event, b []byte) (string, error) {
		if e.Hash != fmt.Sprintf("%x", sha256.Sum256(b)) || e.ID != "sha256-"+e.Hash {
			t.Fatal(e)
		}
		got = append(got, e)
		return "accepted", nil
	})
	if err != nil || report.Accepted != 3 {
		t.Fatal(report, err)
	}
	e := got[0]
	if e.ID != got[2].ID || e.Schema != 1 || e.Kind != "login" || e.Host != "second" || e.Product != "other" || e.User != "" || e.Proc != "p2" || e.Parent != "p1" {
		t.Fatal(e)
	}
	if e.TS != "2026-03-10T06:00:00.123456789Z" || e.OriginalTS != "2026-03-10T09:00:00.123456789+03:00" || e.Observed != "2026-03-10T06:00:00.3Z" || e.Ingested != "2025-12-31T20:03:04Z" {
		t.Fatal(e)
	}
	if len(e.Attrs) != 2 || e.Attrs["Image"] != `C:\Lab\App.exe` || e.Attrs["meta"].([]any)[2] != json.Number("9007199254740993") {
		t.Fatal(e.Attrs)
	}
	e = got[1]
	if e.Observed != e.Ingested || e.Host != "host" || e.Product != "windows" || e.User != "analyst" || e.Locator != "line:2" || e.Attrs == nil {
		t.Fatal(e)
	}
}

func TestMalformedAndScope(t *testing.T) {
	invalid := []string{"", string([]byte{255}), "null", "[]", "{}", "{}{}", strings.Replace(row, "+03:00", "", 1), strings.Replace(row, "123456789", "1234567890", 1), strings.Replace(row, "+03:00", "+24:00", 1)}
	for _, bad := range []string{`"workspace":"elsewhere"`, `"source":"second"`, `"user":42`, `"kind":"other"`, `"id":""`, `"id":".."`, `"host":null`, `"meta":{"x":1,"x":2}`, `"meta":` + strings.Repeat("[", 33) + strings.Repeat("]", 33)} {
		invalid = append(invalid, "{"+bad+","+row[1:])
	}
	report, err := Read(strings.NewReader(strings.Join(invalid, "\n")+"\n"+row), scope, now, func(e model.Event, b []byte) (string, error) {
		if string(b) != row {
			t.Fatal(string(b))
		}
		return "accepted", nil
	})
	if err != nil || report.Invalid != len(invalid) || report.Accepted != 1 {
		t.Fatal(report, err)
	}
}

func TestBounds(t *testing.T) {
	full := row + strings.Repeat(" ", MaxRowBytes-len(row))
	in := full + "\r\n" + full + " \n" + strings.Repeat("a", MaxRowBytes*3) + "\n" + strings.Repeat("!\n", MaxIssues) + row
	report, err := Read(strings.NewReader(in), scope, now, func(e model.Event, b []byte) (string, error) { return "accepted", nil })
	if err != nil || report.Accepted != 2 || report.Invalid != MaxIssues+2 || len(report.Issues) != MaxIssues || report.Issues[0].Line != 2 {
		t.Fatal(report, err)
	}
}

type brokenReader struct{}

func (brokenReader) Read([]byte) (int, error) { return 0, io.ErrUnexpectedEOF }

func TestAbort(t *testing.T) {
	put := func(model.Event, []byte) (string, error) { return "", io.ErrClosedPipe }
	if _, err := Read(io.MultiReader(strings.NewReader(row), brokenReader{}), scope, now, put); !errors.Is(err, io.ErrUnexpectedEOF) {
		t.Fatal(err)
	}
	if _, err := Read(strings.NewReader(row), scope, now, put); !errors.Is(err, io.ErrClosedPipe) {
		t.Fatal(err)
	}
	if _, err := Read(strings.NewReader(row), scope, now, func(model.Event, []byte) (string, error) { return "lost", nil }); err == nil {
		t.Fatal("unknown result accepted")
	}
}
