//go:build darwin || linux || windows

// Command soc-observe takes one explicit sample of its own runtime and
// queues it for manual import. It has no service or network mode.
package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"regexp"
	"runtime"
	"time"
)

type metrics struct {
	OS         string `json:"os"`
	Arch       string `json:"arch"`
	CPUs       int    `json:"logical_cpus"`
	Goroutines int    `json:"collector_goroutines"`
	Heap       uint64 `json:"collector_heap_bytes"`
}

func sample() (time.Time, metrics) {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)
	return time.Now().UTC(), metrics{runtime.GOOS, runtime.GOARCH, runtime.NumCPU(), runtime.NumGoroutine(), m.HeapAlloc}
}

var aliasPattern = regexp.MustCompile(`^[a-zA-Z0-9][a-zA-Z0-9_-]{0,62}$`)

func run(args []string, out, diagnostics io.Writer, observe func() (time.Time, metrics)) error {
	flags := flag.NewFlagSet("soc-observe", flag.ContinueOnError)
	flags.SetOutput(diagnostics)
	collect := flags.Bool("collect", false, "append one sample of this collector's runtime health")
	status := flags.Bool("status", false, "inspect the queue without collecting a sample")
	alias := flags.String("host-alias", "", "operator-chosen alias, required with -collect")
	path := flags.String("queue", "", "private .jsonl queue path for manual import")
	if err := flags.Parse(args); err != nil {
		return err
	}
	if flags.NArg() != 0 || *status == *collect || filepath.Ext(*path) != ".jsonl" {
		return errors.New("choose -collect or -status and provide -queue PATH.jsonl")
	}
	if *collect && !aliasPattern.MatchString(*alias) {
		return errors.New("provide -host-alias with 1–63 ASCII letters, digits, underscores or hyphens, beginning with a letter or digit")
	}
	if *status && *alias != "" {
		return errors.New("-status needs only -queue")
	}
	var info report
	var err error
	if *status {
		_, info, err = readQueue(*path)
	} else {
		info, err = enqueue(*path, *alias, observe)
	}
	if err != nil {
		return err
	}
	return json.NewEncoder(out).Encode(info)
}

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr, sample); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}
