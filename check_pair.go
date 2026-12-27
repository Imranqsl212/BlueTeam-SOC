package main

import (
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"

	"bluesoc/internal/serviceinput"
)

const pairUsage = `Usage: bluesoc check-pair -nginx ABSOLUTE_FILE.jsonl -app ABSOLUTE_FILE.jsonl -route TEMPLATE [-route TEMPLATE ...] [-trust-gateway]

Review two approved offline samples of one service before connecting live readers.
Choose two different private files. Each must contain 1 to 500 complete lines
of up to 64 KiB each, at most 1 MiB in total. Supply 1 to 32 approved route
templates. Use no raw URLs, secrets or private identifiers as arguments.
Only use -trust-gateway after verifying the gateway replaces client IDs and
the application records the same gateway-generated value.
Results contain counts and one suggested check. This command does not upload,
store or follow records. It never opens a service or changes any configuration.`

func checkPair(args []string) int {
	if len(args) == 1 && (args[0] == "-h" || args[0] == "--help" || args[0] == "-help") {
		fmt.Fprintln(os.Stdout, pairUsage)
		return 0
	}
	if err := runCheckPair(args, os.Stdout); err != nil {
		return fail(err)
	}
	return 0
}

func runCheckPair(args []string, w io.Writer) error {
	f := flag.NewFlagSet("check-pair", flag.ContinueOnError)
	f.SetOutput(io.Discard)
	usage := errors.New("invalid options, see check-pair -h")
	paths := map[string]string{}
	for _, name := range []string{"nginx", "app"} {
		f.Func(name, "", func(v string) error {
			if paths[name] != "" || v == "" {
				return usage
			}
			paths[name] = v
			return nil
		})
	}
	var routes []string
	f.Func("route", "", func(v string) error {
		routes = append(routes, v)
		return nil
	})
	var seen, trust bool
	f.BoolFunc("trust-gateway", "", func(v string) error {
		if seen || v != "true" && v != "false" {
			return usage
		}
		seen, trust = true, v == "true"
		return nil
	})
	if f.Parse(args) != nil || f.NArg() != 0 || paths["nginx"] == "" || paths["app"] == "" || paths["nginx"] == paths["app"] {
		return usage
	}
	if err := serviceinput.ValidatePairRoutes(routes); err != nil {
		return err
	}
	nginx, err := readPrivateExport(paths["nginx"], serviceinput.MaxPairBytes, ".jsonl")
	if err != nil {
		return errors.New("check the private Nginx .jsonl sample and the 1 MiB limit (-h)")
	}
	app, err := readPrivateExport(paths["app"], serviceinput.MaxPairBytes, ".jsonl")
	if err != nil {
		return errors.New("check the private application .jsonl sample and the 1 MiB limit (-h)")
	}
	report, err := serviceinput.ReviewPair(nginx, app, routes, trust)
	if err != nil {
		return err
	}
	if err := json.NewEncoder(w).Encode(report); err != nil {
		return errors.New("cannot write the local pair review")
	}
	return nil
}
