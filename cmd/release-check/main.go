// Command release-check validates a local Blue SOC release gate register.
package main

import (
	"bluesoc/internal/releasegate"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"time"
)

func run(args []string, stdout, stderr io.Writer, now func() time.Time) int {
	flags := flag.NewFlagSet("release-check", flag.ContinueOnError)
	flags.SetOutput(stderr)
	path := flags.String("file", "", "offline JSON gate register")
	root := flags.String("root", ".", "root for repository-relative evidence paths")
	sourceRevision := flags.String("source-revision", "", "require this exact source revision for every PASS")
	maxAge := flags.Duration("max-age", 0, "reject PASS evidence older than this duration (optional)")
	if err := flags.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return 0
		}
		return 2
	}
	if flags.NArg() != 0 || *path == "" {
		fmt.Fprintln(stderr, "provide -file PATH.json")
		return 2
	}
	if *maxAge < 0 {
		fmt.Fprintln(stderr, "-max-age cannot be negative")
		return 2
	}
	file, err := os.Open(*path)
	if err != nil {
		fmt.Fprintln(stderr, "open gate register:", err)
		return 2
	}
	defer file.Close()
	evidenceRoot, err := filepath.Abs(*root)
	if err != nil {
		fmt.Fprintln(stderr, "resolve evidence root:", err)
		return 2
	}
	result, err := releasegate.Check(file, releasegate.Options{
		MaxAge:                 *maxAge,
		Now:                    now().UTC(),
		EvidenceRoot:           evidenceRoot,
		ExpectedSourceRevision: *sourceRevision,
	})
	if err != nil {
		fmt.Fprintln(stderr, "invalid gate register:", err)
		return 2
	}
	encoder := json.NewEncoder(stdout)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(result); err != nil {
		fmt.Fprintln(stderr, "write result:", err)
		return 2
	}
	if !result.Ready {
		return 1
	}
	return 0
}

func main() {
	code := run(os.Args[1:], os.Stdout, os.Stderr, time.Now)
	if code != 0 {
		os.Exit(code)
	}
}
