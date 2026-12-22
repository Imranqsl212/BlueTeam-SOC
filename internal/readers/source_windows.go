package readers

import (
	"encoding/binary"
	"os"
	"path/filepath"
	"strings"
	"unsafe"

	win32 "golang.org/x/sys/windows"
)

func openSource(path string) (*os.File, error) {
	// Reject UNC paths, device namespaces, alternate streams and DOS aliases
	// before opening the local drive. The relative NT open prevents following
	// a reparse point at any depth, including a replaced parent directory.
	raw := filepath.FromSlash(path)
	if raw == "" || strings.HasPrefix(raw, `\\`) {
		return nil, ErrSourceType
	}
	// Check before Abs can fold trailing spaces or dots into another name.
	for _, part := range strings.Split(raw, `\`) {
		if part != "." && part != ".." && strings.TrimRight(part, ". ") != part {
			return nil, ErrSourceType
		}
	}
	name, err := filepath.Abs(path)
	if err != nil || len(name) < 4 || len(filepath.VolumeName(name)) != 2 ||
		!filepath.IsLocal(name[3:]) || strings.Contains(name[3:], ":") {
		return nil, ErrSourceType
	}
	// On recent Windows releases IsLocal may allow a DOS device name
	// followed by an extension. Match the private state path policy, even
	// when that name is an intermediate directory or the file is absent.
	for _, part := range strings.Split(name[3:], `\`) {
		stem, _, _ := strings.Cut(part, ".")
		stem = strings.TrimRight(stem, " ")
		if stem != "" && !filepath.IsLocal(stem) {
			return nil, ErrSourceType
		}
	}
	drive, err := win32.UTF16PtrFromString(name[:3])
	if err != nil || win32.GetDriveType(drive) != win32.DRIVE_FIXED {
		return nil, ErrSourceType
	}
	const share = win32.FILE_SHARE_READ | win32.FILE_SHARE_WRITE | win32.FILE_SHARE_DELETE
	root, err := win32.CreateFile(drive, win32.FILE_TRAVERSE|win32.SYNCHRONIZE, share, nil,
		win32.OPEN_EXISTING, win32.FILE_FLAG_BACKUP_SEMANTICS|win32.FILE_FLAG_OPEN_REPARSE_POINT, 0)
	if err != nil {
		return nil, err
	}
	defer win32.CloseHandle(root)
	relative, err := win32.NewNTUnicodeString(name[3:])
	if err != nil {
		return nil, ErrSourceType
	}
	attrs := win32.OBJECT_ATTRIBUTES{
		Length:        uint32(unsafe.Sizeof(win32.OBJECT_ATTRIBUTES{})),
		RootDirectory: root, ObjectName: relative, Attributes: win32.OBJ_CASE_INSENSITIVE | win32.OBJ_DONT_REPARSE,
	}
	var h win32.Handle
	err = win32.NtCreateFile(&h, win32.FILE_GENERIC_READ, &attrs, &win32.IO_STATUS_BLOCK{}, nil,
		win32.FILE_ATTRIBUTE_NORMAL, share, win32.FILE_OPEN,
		win32.FILE_NON_DIRECTORY_FILE|win32.FILE_SYNCHRONOUS_IO_NONALERT|win32.FILE_OPEN_REPARSE_POINT, 0, 0)
	if err != nil {
		if err == win32.STATUS_REPARSE_POINT_ENCOUNTERED || err == win32.STATUS_FILE_IS_A_DIRECTORY {
			return nil, ErrSourceType
		}
		if status, ok := err.(win32.NTStatus); ok {
			return nil, status.Errno()
		}
		return nil, err
	}
	return os.NewFile(uintptr(h), name), nil
}

func sourcePath(f *os.File) (string, error) {
	// openSource has already resolved the absolute path without following links.
	return f.Name(), nil
}

func sourceIdentity(f *os.File, _ os.FileInfo) (sourceID, error) {
	handle := win32.Handle(f.Fd())
	kind, err := win32.GetFileType(handle)
	if err != nil || kind != win32.FILE_TYPE_DISK {
		return sourceID{}, ErrSourceType
	}
	var info win32.ByHandleFileInformation
	if win32.GetFileInformationByHandle(handle, &info) != nil || info.NumberOfLinks != 1 ||
		info.FileAttributes&(win32.FILE_ATTRIBUTE_DEVICE|win32.FILE_ATTRIBUTE_DIRECTORY|win32.FILE_ATTRIBUTE_REPARSE_POINT) != 0 {
		return sourceID{}, ErrSourceType
	}
	// FILE_ID_INFO carries a volume serial and the full 128-bit ID. Never
	// truncate a ReFS identifier or fall back to a path/mtime heuristic.
	var data [24]byte
	if err := win32.GetFileInformationByHandleEx(handle, win32.FileIdInfo, &data[0], uint32(len(data))); err != nil {
		return sourceID{}, err
	}
	id := sourceID{
		device: binary.LittleEndian.Uint64(data[:8]),
		inode:  binary.LittleEndian.Uint64(data[8:16]),
		high:   binary.LittleEndian.Uint64(data[16:]),
	}
	if id.inode == 0 && id.high == 0 {
		return sourceID{}, ErrSourceType
	}
	return id, nil
}
