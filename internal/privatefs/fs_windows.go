package privatefs

import (
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	"golang.org/x/sys/windows"
)

// ErrLockBusy is the native non-blocking LockFileEx conflict.
const ErrLockBusy = windows.ERROR_LOCK_VIOLATION

// Only local paths are allowed. Reject UNC, device namespaces, alternate
// streams and junctions before opening files. Scope a state directory to
// a normal local volume with persistent ACLs.
func localPath(path string, createDirs bool) (string, error) {
	path = filepath.FromSlash(path)
	if path == "" || strings.HasPrefix(path, "\\\\") {
		return "", errUnsafe
	}
	// GetFullPathName (used by Abs) can trim trailing dots and spaces.
	// Check the caller's spelling before it can alias a different entry.
	for _, part := range strings.Split(path, "\\") {
		if part != "." && part != ".." && strings.TrimRight(part, ". ") != part {
			return "", errUnsafe
		}
	}
	path, err := filepath.Abs(path)
	if err != nil || len(filepath.VolumeName(path)) != 2 || len(path) < 4 ||
		!filepath.IsLocal(path[3:]) || strings.Contains(path[3:], ":") {
		return "", errUnsafe
	}
	root, err := windows.UTF16PtrFromString(path[:3])
	if err != nil || windows.GetDriveType(root) != windows.DRIVE_FIXED {
		return "", errUnsafe
	}
	current := path[:3]
	for _, part := range strings.Split(path[3:], "\\") {
		// On newer Windows versions IsLocal can accept DOS device names
		// with extensions. Check the bare name as well for portable state.
		stem, _, _ := strings.Cut(part, ".")
		stem = strings.TrimRight(stem, " ")
		if strings.TrimRight(part, ". ") != part || (stem != "" && !filepath.IsLocal(stem)) {
			return "", errUnsafe
		}
		current = filepath.Join(current, part)
		if current == path && !createDirs {
			break
		}
		name, err := windows.UTF16PtrFromString(current)
		if err != nil {
			return "", err
		}
		attrs, err := windows.GetFileAttributes(name)
		if os.IsNotExist(err) && createDirs {
			sa, securityErr := privateAttributes(true)
			if securityErr != nil {
				return "", securityErr
			}
			if err = windows.CreateDirectory(name, sa); err != nil && !os.IsExist(err) {
				return "", err
			}
			attrs, err = windows.GetFileAttributes(name)
		}
		if err != nil {
			return "", err
		}
		if attrs&windows.FILE_ATTRIBUTE_REPARSE_POINT != 0 || attrs&windows.FILE_ATTRIBUTE_DIRECTORY == 0 {
			return "", errUnsafe
		}
	}
	return path, nil
}

// Set the protected, current-user-only DACL at creation. Never create a
// credential with the parent's potentially wider rights and repair it later.
func privateAttributes(dir bool) (*windows.SecurityAttributes, error) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		return nil, err
	}
	sid := user.User.Sid.String()
	flags := ""
	if dir {
		flags = "OICI"
	}
	sd, err := windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;" + flags + ";FA;;;" + sid + ")")
	if err != nil {
		return nil, err
	}
	return &windows.SecurityAttributes{Length: uint32(unsafe.Sizeof(windows.SecurityAttributes{})), SecurityDescriptor: sd}, nil
}

func protectedHandle(h windows.Handle, dir, database bool) bool {
	kind, err := windows.GetFileType(h)
	if err != nil || kind != windows.FILE_TYPE_DISK {
		return false
	}
	var info windows.ByHandleFileInformation
	if windows.GetFileInformationByHandle(h, &info) != nil ||
		info.FileAttributes&(windows.FILE_ATTRIBUTE_REPARSE_POINT|windows.FILE_ATTRIBUTE_DEVICE) != 0 ||
		(info.FileAttributes&windows.FILE_ATTRIBUTE_DIRECTORY != 0) != dir ||
		(!dir && info.NumberOfLinks != 1) {
		return false
	}
	sd, err := windows.GetSecurityInfo(h, windows.SE_FILE_OBJECT, windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
	if err != nil || !sd.IsValid() {
		return false
	}
	owner, _, err := sd.Owner()
	if err != nil || owner == nil || !owner.IsValid() {
		return false
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil || !owner.Equals(user.User.Sid) {
		return false
	}
	control, _, err := sd.Control()
	if err != nil || (!database && control&windows.SE_DACL_PROTECTED == 0) {
		return false
	}
	acl, _, err := sd.DACL()
	if err != nil || acl == nil || acl.AceCount == 0 {
		return false
	}
	for i := uint32(0); i < uint32(acl.AceCount); i++ {
		var ace *windows.ACCESS_ALLOWED_ACE
		if windows.GetAce(acl, i, &ace) != nil || ace == nil ||
			ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE ||
			ace.Header.AceFlags&windows.INHERIT_ONLY_ACE != 0 {
			return false
		}
		// SidStart is the first DWORD of the SID in a variable-length allowed ACE.
		sid := (*windows.SID)(unsafe.Pointer(&ace.SidStart))
		if !sid.IsValid() || !sid.Equals(owner) {
			return false
		}
	}
	return true
}

// MkdirAll creates missing directories with private DACLs. An existing
// insecure directory is refused without changing its permissions.
func MkdirAll(path string) error {
	path, err := localPath(path, true)
	if err != nil {
		return err
	}
	return CheckDir(path)
}

// Mkdir creates one private directory and never reuses an existing entry.
func Mkdir(path string) error {
	path, err := localPath(path, false)
	if err != nil {
		return err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	sa, err := privateAttributes(true)
	if err != nil {
		return err
	}
	if err = windows.CreateDirectory(name, sa); err != nil {
		return err
	}
	return CheckDir(path)
}

func CheckDir(path string) error {
	f, err := openHandle(path, readOnly, true)
	if err != nil {
		return err
	}
	return f.Close()
}

func CheckFile(path string) error {
	f, err := openFile(path, readOnly)
	if err != nil {
		return err
	}
	return f.Close()
}

func openFile(path string, how mode) (*os.File, error) {
	return openHandle(path, how, false)
}

// CheckDatabaseFile also accepts files created by SQLite inheriting only
// current-account permissions from their protected parent directory.
func CheckDatabaseFile(path string) error {
	if err := CheckDir(filepath.Dir(path)); err != nil {
		return err
	}
	f, err := checkedHandle(path, readOnly, false, true)
	if err != nil {
		return err
	}
	return f.Close()
}
func openHandle(path string, how mode, dir bool) (*os.File, error) {
	return checkedHandle(path, how, dir, false)
}
func checkedHandle(path string, how mode, dir, database bool) (*os.File, error) {
	path, err := localPath(path, false)
	if err != nil {
		return nil, err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return nil, err
	}
	access, disposition := uint32(windows.GENERIC_READ), uint32(windows.OPEN_EXISTING)
	flags := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT)
	// Readers must not block atomic replacement of the spool or receipt.
	share := uint32(windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE)
	var sa *windows.SecurityAttributes
	if dir {
		flags |= windows.FILE_FLAG_BACKUP_SEMANTICS
		access = windows.READ_CONTROL | windows.FILE_READ_ATTRIBUTES
	} else if how != readOnly {
		sa, err = privateAttributes(false)
		if err != nil {
			return nil, err
		}
		access |= windows.GENERIC_WRITE
		disposition = windows.CREATE_NEW
		share = 0
		if how == lockFile {
			disposition = windows.OPEN_ALWAYS
			share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE
		}
	}
	h, err := windows.CreateFile(name, access, share, sa, disposition, flags, 0)
	if err != nil {
		return nil, err
	}
	if !protectedHandle(h, dir, database) {
		windows.CloseHandle(h)
		return nil, errUnsafe
	}
	return os.NewFile(uintptr(h), path), nil
}

func lock(f *os.File, exclusive, nonblock bool) error {
	var flags uint32
	if exclusive {
		flags |= windows.LOCKFILE_EXCLUSIVE_LOCK
	}
	if nonblock {
		flags |= windows.LOCKFILE_FAIL_IMMEDIATELY
	}
	return windows.LockFileEx(windows.Handle(f.Fd()), flags, 0, 1, 0, &windows.Overlapped{})
}

func replace(temp, path string) error {
	from, err := windows.UTF16PtrFromString(temp)
	if err != nil {
		return err
	}
	to, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return err
	}
	err = windows.MoveFileEx(from, to, windows.MOVEFILE_REPLACE_EXISTING|windows.MOVEFILE_WRITE_THROUGH)
	if err != windows.ERROR_ACCESS_DENIED && err != windows.ERROR_SHARING_VIOLATION {
		return err
	}

	// MoveFileEx may reject an open destination even when its readers
	// shared delete access. Obtain DELETE on the old file before requesting
	// POSIX rename semantics so an active lock that denies delete still wins.
	old, err := replacementHandle(path, false)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(old)
	pending, err := replacementHandle(temp, true)
	if err != nil {
		return err
	}
	defer windows.CloseHandle(pending)
	dest, err := localPath(path, false)
	if err != nil {
		return err
	}
	name, err := windows.UTF16FromString(dest)
	if err != nil {
		return err
	}
	// FILE_RENAME_INFO has a variable-length UTF-16 filename. The byte
	// count excludes the terminator. RootDirectory is null for a full path.
	type renameInfo struct {
		flags  uint32
		root   windows.Handle
		length uint32
		first  uint16
	}
	buf := make([]byte, int(unsafe.Offsetof(renameInfo{}.first))+2*len(name))
	info := (*renameInfo)(unsafe.Pointer(&buf[0]))
	info.flags = windows.FILE_RENAME_REPLACE_IF_EXISTS | windows.FILE_RENAME_POSIX_SEMANTICS
	info.length = uint32(2 * (len(name) - 1))
	copy(unsafe.Slice(&info.first, len(name)), name)
	if err := windows.SetFileInformationByHandle(pending, windows.FileRenameInfoEx, &buf[0], uint32(len(buf))); err != nil {
		return err
	}
	// The data was synchronized before publication. The write-through
	// handle also covers the NTFS rename metadata. Propagate flush errors.
	return windows.FlushFileBuffers(pending)
}

func replacementHandle(path string, pending bool) (windows.Handle, error) {
	path, err := localPath(path, false)
	if err != nil {
		return 0, err
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		return 0, err
	}
	access := uint32(windows.DELETE | windows.READ_CONTROL | windows.FILE_READ_ATTRIBUTES)
	flags := uint32(windows.FILE_FLAG_OPEN_REPARSE_POINT)
	if pending {
		access |= windows.GENERIC_WRITE
		flags |= windows.FILE_FLAG_WRITE_THROUGH
	}
	const share = windows.FILE_SHARE_READ | windows.FILE_SHARE_WRITE | windows.FILE_SHARE_DELETE
	h, err := windows.CreateFile(name, access, share, nil, windows.OPEN_EXISTING, flags, 0)
	if err != nil {
		return 0, err
	}
	if !protectedHandle(h, false, false) {
		windows.CloseHandle(h)
		return 0, errUnsafe
	}
	return h, nil
}
