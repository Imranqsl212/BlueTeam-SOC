package wincollector

import (
	"os"

	"golang.org/x/sys/windows"
)

// Compare normalized names on a volume GUID, including when a selection
// uses a short filename or a different drive letter for the same volume.
func finalName(f *os.File) (string, error) {
	const volumeNameGUID = 1
	var name [8192]uint16
	n, err := windows.GetFinalPathNameByHandle(windows.Handle(f.Fd()), &name[0], uint32(len(name)), volumeNameGUID)
	if err != nil || n == 0 || n >= uint32(len(name)) {
		return "", errWatch
	}
	return windows.UTF16ToString(name[:n]), nil
}
