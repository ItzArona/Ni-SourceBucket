//go:build go1.24 && !go1.25 && windows

package storage

import (
	"errors"
	"os"
	"syscall"
	"unsafe"
)

var (
	ntdll                 = syscall.NewLazyDLL("ntdll.dll")
	ntOpenFile            = ntdll.NewProc("NtOpenFile")
	ntSetInformationFile  = ntdll.NewProc("NtSetInformationFile")
	rtlNtStatusToDosError = ntdll.NewProc("RtlNtStatusToDosError")
)

type ntUnicodeString struct {
	Length        uint16
	MaximumLength uint16
	Buffer        *uint16
}

type ntObjectAttributes struct {
	Length                   uint32
	RootDirectory            syscall.Handle
	ObjectName               *ntUnicodeString
	Attributes               uint32
	SecurityDescriptor       uintptr
	SecurityQualityOfService uintptr
}

type ntIOStatusBlock struct {
	Status      uintptr
	Information uintptr
}

type fileRenameInfo struct {
	ReplaceIfExists uint32
	RootDirectory   syscall.Handle
	FileNameLength  uint32
	FileName        [1]uint16
}

func ntCallError(status uintptr) error {
	if int32(status) >= 0 {
		return nil
	}
	code, _, _ := rtlNtStatusToDosError.Call(status)
	return syscall.Errno(code)
}

// Go 1.24 lacks Root.Rename. Native NT calls support source and destination
// directory handles; Win32 FileRenameInfo reserves RootDirectory for zero.
func renameLocal(root *os.Root, from, to string) error {
	expected, err := root.Lstat(from)
	if err != nil || !expected.Mode().IsRegular() {
		return errors.New("invalid temporary object")
	}
	dir, err := root.Open(".")
	if err != nil {
		return err
	}
	defer dir.Close()
	oldName, err := syscall.UTF16FromString(from)
	if err != nil || len(oldName)*2 > 65535 {
		return errors.New("invalid temporary object name")
	}
	unicodeName := ntUnicodeString{Length: uint16((len(oldName) - 1) * 2), MaximumLength: uint16(len(oldName) * 2), Buffer: &oldName[0]}
	attributes := ntObjectAttributes{Length: uint32(unsafe.Sizeof(ntObjectAttributes{})), RootDirectory: syscall.Handle(dir.Fd()), ObjectName: &unicodeName, Attributes: 0x40}
	var h syscall.Handle
	var statusBlock ntIOStatusBlock
	status, _, _ := ntOpenFile.Call(uintptr(unsafe.Pointer(&h)), 0x00100000|0x00010000|syscall.GENERIC_READ,
		uintptr(unsafe.Pointer(&attributes)), uintptr(unsafe.Pointer(&statusBlock)),
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE,
		0x00200000|0x00000020)
	if err = ntCallError(status); err != nil {
		return err
	}
	f := os.NewFile(uintptr(h), from)
	defer f.Close()
	actual, err := f.Stat()
	if err != nil || !actual.Mode().IsRegular() || !os.SameFile(expected, actual) {
		return errors.New("temporary object changed")
	}
	newName, err := syscall.UTF16FromString(to)
	if err != nil {
		return err
	}
	newName = newName[:len(newName)-1]
	offset := int(unsafe.Offsetof(fileRenameInfo{}.FileName))
	buffer := make([]byte, offset+2*len(newName))
	info := (*fileRenameInfo)(unsafe.Pointer(&buffer[0]))
	info.RootDirectory = syscall.Handle(dir.Fd())
	info.FileNameLength = uint32(2 * len(newName))
	copy(unsafe.Slice((*uint16)(unsafe.Pointer(&buffer[offset])), len(newName)), newName)
	status, _, _ = ntSetInformationFile.Call(f.Fd(), uintptr(unsafe.Pointer(&statusBlock)), uintptr(unsafe.Pointer(&buffer[0])), uintptr(len(buffer)), 10)
	return ntCallError(status)
}
