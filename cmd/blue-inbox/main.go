//go:build unix

// Command blue-inbox receives notifications for one explicitly configured
// local service. It requires no Node.js runtime, SMTP or third-party account.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
	"time"

	"bluesoc/internal/serviceinbox"
)

const usage = `blue-inbox init -dir ABSOLUTE -workspace ID -service ID -receiver ID -port PORT
blue-inbox serve -dir ABSOLUTE
blue-inbox test -dir ABSOLUTE
blue-inbox receipt -dir ABSOLUTE -id DELIVERY_ID
blue-inbox status -dir ABSOLUTE
blue-inbox list -dir ABSOLUTE [-limit 20] [-all] [-json]
blue-inbox checkout -dir ABSOLUTE -id DELIVERY_ID [-id DELIVERY_ID ...]

Test sends one local channel check to the running inbox. It creates no panel entry.
Receipt looks up one ID, including rotated receipts. It sends nothing and changes no read marks.
List shows unread notifications, newest to oldest. Use -all to include retained, checked notifications.
Checkout marks up to 20 selected local entries as read in one update.
It never acknowledges a panel delivery or changes a case.`

var (
	errUsage       = errors.New("invalid inbox arguments, run blue-inbox help")
	errReceiptRead = errors.New("delivery unconfirmed, cannot read this inbox. Check the original path, ownership, permissions and journal integrity")
)

func main() {
	if len(os.Args) == 1 || os.Args[1] == "help" || os.Args[1] == "--help" || os.Args[1] == "-h" {
		fmt.Println(usage)
		return
	}
	if os.Geteuid() == 0 {
		fmt.Fprintln(os.Stderr, "Use an unprivileged account for the local inbox.")
		os.Exit(2)
	}
	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	err := run(ctx, os.Args[1:], os.Stdout)
	cancel()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, out io.Writer) error {
	if len(args) == 0 {
		return errUsage
	}
	flags := flag.NewFlagSet("blue-inbox", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	dir := flags.String("dir", "", "private absolute inbox directory")
	t := serviceinbox.Target{Channel: "webhook"}
	var ids []string
	var all, asJSON bool
	var limit int
	switch args[0] {
	case "init":
		flags.StringVar(&t.Workspace, "workspace", "", "workspace ID")
		flags.StringVar(&t.Service, "service", "", "service ID")
		flags.StringVar(&t.ID, "receiver", "", "receiver ID")
		flags.IntVar(&t.Port, "port", 0, "local port")
	case "serve", "status", "test":
	case "list":
		flags.BoolVar(&all, "all", false, "include checked entries")
		flags.BoolVar(&asJSON, "json", false, "print machine-readable JSON")
		flags.IntVar(&limit, "limit", serviceinbox.MaxCheckout, "maximum entries")
	case "receipt", "checkout":
		maxIDs := serviceinbox.MaxCheckout
		if args[0] == "receipt" {
			maxIDs = 1
		}
		flags.Func("id", "delivery ID", func(id string) error {
			if len(ids) >= maxIDs {
				return errUsage
			}
			ids = append(ids, id)
			return nil
		})
	default:
		return errUsage
	}
	if flags.Parse(args[1:]) != nil || flags.NArg() != 0 || *dir == "" {
		return errUsage
	}
	if (args[0] == "receipt" || args[0] == "checkout") && len(ids) == 0 {
		return errUsage
	}
	write := json.NewEncoder(out).Encode
	if args[0] == "receipt" {
		info, err := serviceinbox.LookupReceipt(*dir, ids[0])
		if errors.Is(err, serviceinbox.ErrState) || errors.Is(err, serviceinbox.ErrConfig) {
			return errReceiptRead
		}
		if err != nil {
			return err
		}
		return write(info)
	}
	if args[0] == "init" {
		if err := serviceinbox.Init(*dir, t); err != nil {
			return err
		}
		return write(t)
	}
	box, err := serviceinbox.Open(*dir)
	if err != nil {
		return err
	}
	switch args[0] {
	case "serve":
		return box.Serve(ctx, func() { fmt.Fprintln(out, "Blue Inbox ready on local loopback") })
	case "test":
		entry, err := box.SendTest(ctx)
		if err != nil {
			return err
		}
		return write(entry)
	case "status":
		status, _, err := box.List(0, false)
		if err != nil {
			return err
		}
		return write(status)
	case "checkout":
		entries, err := box.CheckoutMany(ids)
		if err != nil {
			return err
		}
		// Preserve the original single-entry JSON response.
		if len(entries) == 1 {
			return write(entries[0])
		}
		return write(entries)
	case "list":
		if limit < 1 || limit > serviceinbox.MaxEntries {
			return errUsage
		}
		status, entries, err := box.List(limit, all)
		if err != nil {
			return err
		}
		if asJSON {
			return write(entries)
		}
		if _, err = fmt.Fprintf(out, "%d unread, %d retained, showing %d\n", status.Unread, status.Retained, len(entries)); err != nil {
			return err
		}
		if reason := status.Storage.ReceiveBlock; reason != "" {
			if _, err = fmt.Fprintf(out, "New receipts paused (%s). Check inbox status and local storage.\n", reason); err != nil {
				return err
			}
		}
		if reason := status.Storage.CheckoutBlock; reason != "" {
			if _, err = fmt.Fprintf(out, "New read marks paused (%s). Existing read marks are unchanged.\n", reason); err != nil {
				return err
			}
		}
		for _, entry := range entries {
			label := "unread"
			if entry.CheckedAt != nil {
				label = "checked"
			}
			if _, err = fmt.Fprintf(out, "\n%s (%s)\n%s\nDelivery ID %s\n", entry.ReceivedAt.Format(time.RFC3339), label, entry.Text, entry.ID); err != nil {
				return err
			}
		}
		return nil
	}
	return errUsage
}
