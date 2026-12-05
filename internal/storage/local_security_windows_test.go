//go:build windows

package storage

import (
	"context"
	"os"
	"path/filepath"
	"syscall"
	"testing"
	"unsafe"
)

type testWindowsACL struct {
	Revision  byte
	Reserved  byte
	Size      uint16
	Count     uint16
	Reserved2 uint16
}

type testWindowsACE struct {
	Type  byte
	Flags byte
	Size  uint16
	Mask  uint32
	SID   uint32
}

func assertPrivateWindowsACL(t *testing.T, file *os.File, directory bool) {
	t.Helper()
	var dacl, descriptor unsafe.Pointer
	status, _, _ := getHandleSecurity.Call(file.Fd(), 1, 0x00000004, 0, 0, uintptr(unsafe.Pointer(&dacl)), 0, uintptr(unsafe.Pointer(&descriptor)))
	if status != 0 || dacl == nil || descriptor == nil {
		t.Fatalf("cannot inspect Windows DACL: status %d", status)
	}
	defer securityLocalFree.Call(uintptr(descriptor))
	var control uint16
	var revision uint32
	ok, _, _ := getDescriptorControl.Call(uintptr(descriptor), uintptr(unsafe.Pointer(&control)), uintptr(unsafe.Pointer(&revision)))
	if ok == 0 || control&0x1000 == 0 {
		t.Fatal("Windows DACL is not protected against inheritance")
	}
	acl := (*testWindowsACL)(dacl)
	if acl.Count != 1 || acl.Size < uint16(unsafe.Sizeof(testWindowsACL{}))+8 {
		t.Fatalf("expected exactly one current-user ACE, got %d", acl.Count)
	}
	ace := (*testWindowsACE)(unsafe.Add(dacl, unsafe.Sizeof(testWindowsACL{})))
	if ace.Type != 0 || ace.Flags&0x10 != 0 || ace.Mask != 0x001f01ff {
		t.Fatalf("ACE type/flags/access invalid: type=%d flags=%x mask=%x", ace.Type, ace.Flags, ace.Mask)
	}
	if directory && ace.Flags&3 != 3 {
		t.Fatal("Windows root DACL does not inherit into child objects")
	}
	sid := (*syscall.SID)(unsafe.Pointer(&ace.SID))
	actual, err := sid.String()
	expected, expectedErr := localUserSID()
	if err != nil || expectedErr != nil || actual != expected {
		t.Fatalf("Windows ACL includes a different user: actual=%q expected=%q", actual, expected)
	}
}

func TestWindowsLocalObjectProtectedACL(t *testing.T) {
	parent := t.TempDir()
	boundary, err := os.OpenRoot(parent)
	if err != nil {
		t.Fatal(err)
	}
	dir, err := boundary.Open(".")
	if err != nil {
		boundary.Close()
		t.Fatal(err)
	}
	security, err := openLocalSecurityHandle(syscall.Handle(dir.Fd()), "")
	if err != nil {
		dir.Close()
		boundary.Close()
		t.Fatal(err)
	}
	// Deliberately broad parent ACL: the engine must not inherit Everyone access.
	sid, err := localUserSID()
	if err != nil {
		t.Fatal(err)
	}
	if err = setLocalDACL(security.Fd(), "D:P(A;OICI;FA;;;"+sid+")(A;OICI;FA;;;WD)"); err != nil {
		t.Fatal(err)
	}
	security.Close()
	dir.Close()
	boundary.Close()
	rootPath := filepath.Join(parent, "objects")
	m := New(rootPath, testMasterKey())
	o, err := m.Put(context.Background(), "local", testKey, "mod.jar", testSource(t, []byte("private bytes")), "p", "v")
	if err != nil {
		t.Fatal(err)
	}
	root, err := os.OpenRoot(rootPath)
	if err != nil {
		t.Fatal(err)
	}
	defer root.Close()
	rootFile, err := root.Open(".")
	if err != nil {
		t.Fatal(err)
	}
	defer rootFile.Close()
	assertPrivateWindowsACL(t, rootFile, true)
	object, err := root.Open(o.Key)
	if err != nil {
		t.Fatal(err)
	}
	defer object.Close()
	assertPrivateWindowsACL(t, object, false)
}
