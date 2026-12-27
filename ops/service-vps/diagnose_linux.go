package main

import (
	"errors"
	"fmt"
	"os"
	"syscall"

	"bluesoc/internal/serviceinput"
)

// The process can serve HTTP while its readers have no writing room.
// Inspect only the local profile, filesystem and approved input metadata.
// This command never needs the owner's credential or opens the database.
func (s site) diagnose() error {
	issue := false
	active := ""
	if s.busy() {
		state, ok := s.current()
		if ok && state.ready() && s.busy() {
			fmt.Println("panel=ready")
			// The unqualified home page opens a training workspace. Point the
			// operator at this profile without putting a credential in the URL.
			fmt.Printf("services_url=%s/#services?workspace=%s\n", state.origin(), workspace)
			active = state.Approval
			if active == "" {
				fmt.Println("approval=unknown")
				issue = true
			}
		} else {
			fmt.Println("panel=unconfirmed")
			issue = true
		}
	} else {
		fmt.Println("panel=stopped")
	}
	var fs syscall.Statfs_t
	if syscall.Statfs(s.file("evidence"), &fs) != nil || fs.Bsize <= 0 {
		fmt.Println("storage=unknown")
		issue = true
	} else {
		available := fs.Bavail * uint64(fs.Bsize)
		status := "reserve_present"
		if available < serviceinput.ServiceReserve {
			status, issue = "below_reserve", true
		}
		fmt.Printf("storage=%s available_bytes=%d reserve_bytes=%d\n", status, available, serviceinput.ServiceReserve)
		if status == "below_reserve" {
			fmt.Println("Restore free space. Retain all evidence, source exports and backups.")
		}
	}
	v, err := s.scope()
	if err != nil {
		return err
	}
	if active != "" && active != v.digest {
		fmt.Println("approval=changed")
		fmt.Println("Review the selected kit, owner policy and export identities before restarting.")
		issue = true
	}
	for _, item := range v.inputs {
		info, err := os.Lstat(s.file("inputs/" + item.File))
		if err != nil || !info.Mode().IsRegular() {
			return errProfile
		}
		fmt.Printf("source=%s format=%s file_bytes=%d\n", item.Name, item.Format, info.Size())
	}
	if c := v.check; c != nil {
		fmt.Printf("source=%s format=availability configured=yes\n", c.Source)
		fmt.Println("Check Services for application readiness. This command sends no request to the monitored application.")
	}
	fmt.Println("Check Infrastructure for last receipts and reader errors. Writes also require batch space and workspace capacity.")
	if issue {
		return errors.New("review the reported conditions before relying on fresh service data")
	}
	return nil
}
