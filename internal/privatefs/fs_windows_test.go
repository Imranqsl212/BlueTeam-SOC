package privatefs

import (
	"errors"
	"io"
	"os"
	"path/filepath"
	"testing"
	"unsafe"

	"golang.org/x/sys/windows"
)

// Native Windows coverage. Fixtures contain no private material and are made
// inside a disposable, current-user-only directory.
func TestWindowsRejectsAdditionalTrustees(t *testing.T) {
	dir := privateDir(t)
	path := filepath.Join(dir, "synthetic")
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	sa, err := privateAttributes(false)
	if err != nil {
		t.Fatal(err)
	}
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	sid := user.User.Sid.String()
	sa.SecurityDescriptor, err = windows.SecurityDescriptorFromString("O:" + sid + "D:P(A;;FA;;;" + sid + ")(A;;FR;;;AU)")
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_WRITE, 0, sa, windows.CREATE_NEW, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	if err := windows.CloseHandle(h); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFile(path, 1); err == nil {
		t.Fatal("accepted additional trustee")
	}
	if err := WriteFile(path, []byte("x")); err == nil {
		t.Fatal("replaced non-private file")
	}
	if _, err := os.Lstat(path); err != nil {
		t.Fatal("missing synthetic file")
	}
}

// Inspect the descriptor independently of the read path, including after an
// atomic replacement. Read success alone would not prove that the original
// owner-only DACL survived a rename.
func TestWindowsProtectedOwnerOnlyState(t *testing.T) {
	user, err := windows.GetCurrentProcessToken().GetTokenUser()
	if err != nil {
		t.Fatal(err)
	}
	check := func(path string) {
		t.Helper()
		sd, err := windows.GetNamedSecurityInfo(path, windows.SE_FILE_OBJECT,
			windows.OWNER_SECURITY_INFORMATION|windows.DACL_SECURITY_INFORMATION)
		if err != nil {
			t.Fatal(err)
		}
		owner, _, err := sd.Owner()
		if err != nil || owner == nil || !owner.Equals(user.User.Sid) {
			t.Fatal("unexpected state owner", err)
		}
		control, _, err := sd.Control()
		if err != nil || control&windows.SE_DACL_PROTECTED == 0 {
			t.Fatal("state ACL can inherit external grants", err)
		}
		acl, _, err := sd.DACL()
		if err != nil || acl == nil || acl.AceCount != 1 {
			t.Fatal("expected a single access entry", err)
		}
		var ace *windows.ACCESS_ALLOWED_ACE
		if err := windows.GetAce(acl, 0, &ace); err != nil || ace == nil ||
			ace.Header.AceType != windows.ACCESS_ALLOWED_ACE_TYPE ||
			ace.Header.AceFlags&(windows.INHERITED_ACE|windows.INHERIT_ONLY_ACE) != 0 ||
			!(*windows.SID)(unsafe.Pointer(&ace.SidStart)).Equals(user.User.Sid) {
			t.Fatal("expected an explicit access grant only to this account", err)
		}
	}
	dir := privateDir(t)
	check(dir)
	path := filepath.Join(dir, "receipt")
	for _, data := range []string{"1\n", "2\n"} {
		if err := WriteFile(path, []byte(data)); err != nil {
			t.Fatal(err)
		}
		check(path)
	}
	inherited := filepath.Join(dir, "inherited")
	if err := os.WriteFile(inherited, nil, 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := ReadFile(inherited, 1); !errors.Is(err, errUnsafe) {
		t.Fatal("an inherited DACL must be rejected", err)
	}
}

// A plain Win32 handle, with no privatefs wrapper, must exclude the agent.
// Check both directions and ensure that a held agent lock cannot be renamed.
func TestWindowsNativeByteRangeLock(t *testing.T) {
	path := filepath.Join(privateDir(t), "agent.lock")
	if err := WriteFile(path, nil); err != nil {
		t.Fatal(err)
	}
	name, err := windows.UTF16PtrFromString(path)
	if err != nil {
		t.Fatal(err)
	}
	h, err := windows.CreateFile(name, windows.GENERIC_READ|windows.GENERIC_WRITE,
		windows.FILE_SHARE_READ|windows.FILE_SHARE_WRITE|windows.FILE_SHARE_DELETE,
		nil, windows.OPEN_EXISTING, windows.FILE_ATTRIBUTE_NORMAL, 0)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(h)
	const flags = windows.LOCKFILE_EXCLUSIVE_LOCK | windows.LOCKFILE_FAIL_IMMEDIATELY
	if err := windows.LockFileEx(h, flags, 0, 1, 0, &windows.Overlapped{}); err != nil {
		t.Fatal(err)
	}
	if !WriterBusy(path) {
		t.Fatal("diagnostics missed a native lock")
	}
	if other, err := TryLockShared(path); err == nil {
		other.Close()
		t.Fatal("reader ignored a native exclusive lock")
	} else if !errors.Is(err, ErrLockBusy) {
		t.Fatal("expected native contention", err)
	}
	if other, err := TryLock(path); err == nil {
		other.Close()
		t.Fatal("agent ignored a native lock")
	} else if !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		t.Fatal("expected lock contention", err)
	}
	if err := windows.UnlockFileEx(h, 0, 1, 0, &windows.Overlapped{}); err != nil {
		t.Fatal(err)
	}
	shared, err := TryLockShared(path)
	if err != nil {
		t.Fatal(err)
	}
	defer shared.Close()
	if err := windows.LockFileEx(h, windows.LOCKFILE_FAIL_IMMEDIATELY, 0, 1, 0, &windows.Overlapped{}); err != nil {
		t.Fatal("native reader could not share the same byte", err)
	}
	if err := windows.UnlockFileEx(h, 0, 1, 0, &windows.Overlapped{}); err != nil {
		t.Fatal(err)
	}
	if err := windows.LockFileEx(h, flags, 0, 1, 0, &windows.Overlapped{}); !errors.Is(err, ErrLockBusy) {
		t.Fatal("native writer did not see the reader", err)
	}
	if err := shared.Close(); err != nil {
		t.Fatal(err)
	}
	held, err := TryLock(path)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := windows.LockFileEx(h, flags, 0, 1, 0, &windows.Overlapped{}); !errors.Is(err, windows.ERROR_LOCK_VIOLATION) {
		t.Fatal("native writer did not see the agent lock", err)
	}
	if err := os.Rename(path, path+".new"); err == nil {
		t.Fatal("a held lock file was moved")
	}
}

func TestWindowsRejectsDeviceNamesAndAlternateStreams(t *testing.T) {
	dir := privateDir(t)
	for _, p := range []string{
		"NUL", "aux.txt", "Aux .txt", "com1.bin", "LPT2.tar.gz", "file:other", "state.", "state ",
		filepath.Join("aux.txt", "child"),
	} {
		if _, err := localPath(filepath.Join(dir, p), false); err == nil {
			t.Fatalf("accepted %s", p)
		}
	}
}

func TestWindowsReplacementPreservesReadersAndPrivateState(t *testing.T) {
	path := filepath.Join(privateDir(t), "receipt # \U0001f9ea.txt")
	var readers []*os.File
	for _, version := range []string{"first", "second", "third"} {
		if err := WriteFile(path, []byte(version)); err != nil {
			t.Fatal(err)
		}
		reader, err := OpenRead(path)
		if err != nil {
			t.Fatal(err)
		}
		defer reader.Close()
		readers = append(readers, reader)
	}
	for i, expected := range []string{"first", "second", "third"} {
		b, err := io.ReadAll(readers[i])
		if err != nil || string(b) != expected {
			t.Fatal("unexpected reader contents", i, err)
		}
	}
}

func TestWindowsReplacementRespectsLockDeleteDenial(t *testing.T) {
	path := filepath.Join(privateDir(t), "active.lock")
	if err := WriteFile(path, []byte("preserved")); err != nil {
		t.Fatal(err)
	}
	held, err := TryLock(path)
	if err != nil {
		t.Fatal(err)
	}
	defer held.Close()
	if err := WriteFile(path, []byte("unexpected")); err == nil {
		t.Fatal("replaced a held lock")
	}
	if !WriterBusy(path) {
		t.Fatal("lost lock after refused replacement")
	}
	if err := held.Close(); err != nil {
		t.Fatal(err)
	}
	if b, err := ReadFile(path, 64); err != nil || string(b) != "preserved" {
		t.Fatal("original contents changed", err)
	}
}
