package privatefs

import (
	"os"
	"path/filepath"
)

// OpenNew creates a private file only if the name is unused. On Windows the
// owner and protected DACL are supplied to CreateFile, even when the token's
// default owner differs from the current user's SID.
func OpenNew(path string) (*os.File, error) {
	if err := CheckDir(filepath.Dir(path)); err != nil {
		return nil, err
	}
	return openFile(path, newFile)
}
