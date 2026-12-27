package main

import (
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"runtime"
	"strings"

	"bluesoc/internal/privatefs"
	"bluesoc/internal/serviceinput"
)

const prepareUsage = `Usage: bluesoc prepare-export -format docker|cloudtrail|cloudflare -file ABSOLUTE_FILE [-refs ABSOLUTE_LIST.json]
        repeat with -out NEW_ABSOLUTE_FILE.jsonl -confirm REVIEW_SHA256 to write

Review a private offline export before importing it into a service.
Select a file of at most 4 MiB, 500 records and 64 KiB per record.
Docker requires .jsonl. Cloudflare accepts .jsonl zone firewall_events for one
approved service. CloudTrail accepts .jsonl or one Records array in .json.
Both cloud formats also accept .gz (one member, up to 8 MiB expanded).
Use an existing private directory and regular files owned only by your account.
Optional CloudTrail refs explicitly permit matching principal_ids and resource_arns.
They remain readable in the prepared JSONL. Never supply credentials or daemon files.
There is no upload or database access. Review the new file before importing.`

func prepareExport(args []string) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || args[0] == "-help") {
		fmt.Fprintln(os.Stdout, prepareUsage)
		return 0
	}
	if err := runPrepareExport(args, os.Stdout); err != nil {
		return fail(err)
	}
	return 0
}

func runPrepareExport(args []string, w io.Writer) error {
	// Do not echo malformed flags or paths. Files are never passed to the
	// main command's database, Fleet, web server or provider setup.
	f := flag.NewFlagSet("prepare-export", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	values := map[string]string{}
	usage := errors.New("check prepare-export options with -h")
	for _, name := range []string{"format", "file", "refs", "out", "confirm"} {
		f.Func(name, "", func(value string) error {
			if values[name] != "" || value == "" {
				return usage
			}
			values[name] = value
			return nil
		})
	}
	if f.Parse(args) != nil || f.NArg() != 0 {
		return usage
	}
	format, source, list := values["format"], values["file"], values["refs"]
	dest, confirm := values["out"], values["confirm"]
	if source == "" || format != "cloudtrail" && list != "" {
		return usage
	}
	if (dest == "") != (confirm == "") {
		return errors.New("review without -out or -confirm first, then supply both options together")
	}
	extensions := []string{".jsonl"}
	switch format {
	case "cloudflare":
		extensions = append(extensions, ".jsonl.gz")
	case "cloudtrail":
		extensions = append(extensions, ".json", ".json.gz", ".jsonl.gz")
	case "docker": // Plain JSONL only.
	default:
		return usage
	}
	input, err := readPrivateExport(source, serviceinput.MaxExportBytes, extensions...)
	if err != nil {
		return errors.New("check the private export file, its extension and the 4 MiB limit (-h)")
	}
	var refs []byte
	if list != "" {
		refs, err = readPrivateExport(list, serviceinput.MaxRowBytes, ".json")
		if err != nil || len(refs) == 0 {
			return errors.New("check the private nonempty refs JSON file and the 64 KiB limit")
		}
	}
	review, prepared, err := serviceinput.PrepareExport(format, input, refs)
	if err != nil {
		return err
	}
	mode := "review"
	notice := "Inspect the counts. Repeat with -out NEW_ABSOLUTE_FILE.jsonl -confirm REVIEW_SHA256 only if approved."
	if dest != "" {
		if review.ReviewSHA256 != confirm {
			return errors.New("review digest mismatch, repeat without -out and -confirm before writing")
		}
		if err = writePrepared(dest, prepared); err != nil {
			return err
		}
		mode = "written"
		notice = "Keep the file private. Review it before import. Nothing was uploaded."
	}
	if review.WithARN+review.WithPrincipal > 0 {
		notice += " Selected identifiers and resource names are readable in the JSONL."
	}
	switch format {
	case "docker":
		notice += " Container IDs remain readable in the JSONL."
	case "cloudflare":
		notice += " Check the service and time range. Prepared rows contain pseudonymous decision IDs. Counts include repeated matches."
	case "cloudtrail":
		notice += " Event UUIDs remain readable in the JSONL. A write request does not establish a change."
	}
	if err = json.NewEncoder(w).Encode(struct {
		Mode   string `json:"mode"`
		Notice string `json:"notice"`
		serviceinput.ExportReview
	}{mode, notice, review}); err != nil {
		return errors.New("cannot write the local export review")
	}
	return nil
}

func privateExportPath(path string, suffixes ...string) (string, bool) {
	path = filepath.FromSlash(path)
	if !filepath.IsAbs(path) || filepath.Clean(path) != path || privatefs.RestrictedSource("", path) {
		return "", false
	}
	matches := false
	for _, suffix := range suffixes {
		if strings.HasSuffix(strings.ToLower(path), suffix) {
			matches = true
		}
	}
	dir := filepath.Dir(path)
	if !matches || privatefs.CheckDir(dir) != nil {
		return "", false
	}
	// Windows privatefs already disallows reparse points and remote paths.
	// Allow canonical Unix aliases such as /tmp, but recheck their targets.
	if runtime.GOOS != "windows" {
		resolved, err := filepath.EvalSymlinks(dir)
		if err != nil {
			return "", false
		}
		path = filepath.Join(resolved, filepath.Base(path))
		if privatefs.RestrictedSource("", path) {
			return "", false
		}
	}
	return path, true
}

func readPrivateExport(path string, limit int64, suffixes ...string) ([]byte, error) {
	name, ok := privateExportPath(path, suffixes...)
	if !ok {
		return nil, errors.New("expected an absolute local path to a private export")
	}
	return privatefs.ReadFile(name, limit)
}

func writePrepared(dest string, data []byte) error {
	failed := errors.New("choose a new absolute .jsonl path in a private directory with space and hard-link support")
	path, ok := privateExportPath(dest, ".jsonl")
	if !ok || !os.IsNotExist(privatefs.CheckFile(path)) {
		return failed
	}
	// Like backup publication, create the final name only after closing
	// a complete, synced private file. Never replace an existing entry.
	stage := filepath.Join(filepath.Dir(path), ".prepare-"+rand.Text())
	f, err := privatefs.OpenNew(stage)
	if err != nil {
		return failed
	}
	defer os.Remove(stage)
	if _, err = f.Write(data); err == nil {
		err = f.Sync()
	}
	if e := f.Close(); err != nil || e != nil {
		return failed
	}
	if os.Link(stage, path) != nil {
		return failed
	}
	return nil
}
