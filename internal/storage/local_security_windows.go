//go:build windows

package storage

import (
	"errors"
	"os"
	"runtime"
	"sync"
	"syscall"
	"unsafe"
)

var (
	securityAdvapi            = syscall.NewLazyDLL("advapi32.dll")
	securityKernel            = syscall.NewLazyDLL("kernel32.dll")
	securityNTDLL             = syscall.NewLazyDLL("ntdll.dll")
	convertSecurityDescriptor = securityAdvapi.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	getDescriptorDACL         = securityAdvapi.NewProc("GetSecurityDescriptorDacl")
	setHandleSecurity         = securityAdvapi.NewProc("SetSecurityInfo")
	getHandleSecurity         = securityAdvapi.NewProc("GetSecurityInfo")
	getDescriptorControl      = securityAdvapi.NewProc("GetSecurityDescriptorControl")
	securityLocalFree         = securityKernel.NewProc("LocalFree")
	securityNtOpen            = securityNTDLL.NewProc("NtOpenFile")
	securityNtError           = securityNTDLL.NewProc("RtlNtStatusToDosError")
	currentSIDOnce            sync.Once
	currentSIDValue           string
	currentSIDError           error
)

type securityUnicodeString struct {
	Length        uint16
	MaximumLength uint16
	Buffer        *uint16
}

type securityObjectAttributes struct {
	Length                   uint32
	RootDirectory            syscall.Handle
	ObjectName               *securityUnicodeString
	Attributes               uint32
	SecurityDescriptor       uintptr
	SecurityQualityOfService uintptr
}

type securityIOStatus struct {
	Status      uintptr
	Information uintptr
}

func localUserSID() (string, error) {
	currentSIDOnce.Do(func() {
		process, err := syscall.GetCurrentProcess()
		if err != nil {
			currentSIDError = err
			return
		}
		var token syscall.Token
		if err = syscall.OpenProcessToken(process, syscall.TOKEN_QUERY, &token); err != nil {
			currentSIDError = err
			return
		}
		defer token.Close()
		user, err := token.GetTokenUser()
		if err != nil {
			currentSIDError = err
			return
		}
		currentSIDValue, currentSIDError = user.User.Sid.String()
	})
	return currentSIDValue, currentSIDError
}

func openLocalSecurityHandle(parent syscall.Handle, name string) (*os.File, error) {
	utf16Name, err := syscall.UTF16FromString(name)
	if err != nil || len(utf16Name)*2 > 65535 {
		return nil, errors.New("invalid local security object name")
	}
	unicodeName := securityUnicodeString{Length: uint16((len(utf16Name) - 1) * 2), MaximumLength: uint16(len(utf16Name) * 2), Buffer: &utf16Name[0]}
	attributes := securityObjectAttributes{Length: uint32(unsafe.Sizeof(securityObjectAttributes{})), RootDirectory: parent, ObjectName: &unicodeName, Attributes: 0x40 | 0x1000}
	var handle syscall.Handle
	var statusBlock securityIOStatus
	status, _, _ := securityNtOpen.Call(uintptr(unsafe.Pointer(&handle)), 0x00100000|0x00040000|0x00020000|0x80,
		uintptr(unsafe.Pointer(&attributes)), uintptr(unsafe.Pointer(&statusBlock)),
		syscall.FILE_SHARE_READ|syscall.FILE_SHARE_WRITE|syscall.FILE_SHARE_DELETE, 0x00200000|0x00000020)
	runtime.KeepAlive(utf16Name)
	if int32(status) < 0 {
		code, _, _ := securityNtError.Call(status)
		return nil, syscall.Errno(code)
	}
	return os.NewFile(uintptr(handle), name), nil
}

func setLocalDACL(handle uintptr, sddl string) error {
	value, err := syscall.UTF16PtrFromString(sddl)
	if err != nil {
		return errors.New("invalid local security descriptor")
	}
	var descriptor uintptr
	ok, _, _ := convertSecurityDescriptor.Call(uintptr(unsafe.Pointer(value)), 1, uintptr(unsafe.Pointer(&descriptor)), 0)
	runtime.KeepAlive(value)
	if ok == 0 {
		return errors.New("cannot construct private local security descriptor")
	}
	defer securityLocalFree.Call(descriptor)
	var present, defaulted uint32
	var dacl uintptr
	ok, _, _ = getDescriptorDACL.Call(descriptor, uintptr(unsafe.Pointer(&present)), uintptr(unsafe.Pointer(&dacl)), uintptr(unsafe.Pointer(&defaulted)))
	if ok == 0 || present == 0 || dacl == 0 {
		return errors.New("private local security descriptor has no DACL")
	}
	// A protected DACL disables inherited access from shared parent directories.
	status, _, _ := setHandleSecurity.Call(handle, 1, 0x00000004|0x80000000, 0, 0, dacl, 0)
	if status != 0 {
		return errors.New("cannot apply private Windows local storage ACL")
	}
	return nil
}

func secureLocalRoot(root *os.Root) error {
	sid, err := localUserSID()
	if err != nil {
		return errors.New("cannot identify local storage Windows user")
	}
	dir, err := root.Open(".")
	if err != nil {
		return errors.New("cannot open local storage directory for ACL protection")
	}
	defer dir.Close()
	secured, err := openLocalSecurityHandle(syscall.Handle(dir.Fd()), "")
	if err != nil {
		return errors.New("local storage root requires permission to set a private Windows ACL")
	}
	defer secured.Close()
	expected, err := dir.Stat()
	actual, statErr := secured.Stat()
	if err != nil || statErr != nil || !actual.IsDir() || !os.SameFile(expected, actual) {
		return errors.New("local storage directory changed during ACL protection")
	}
	return setLocalDACL(secured.Fd(), "D:P(A;OICI;FA;;;"+sid+")")
}

func secureLocalFile(root *os.Root, file *os.File, name string) error {
	sid, err := localUserSID()
	if err != nil {
		return errors.New("cannot identify local storage Windows user")
	}
	dir, err := root.Open(".")
	if err != nil {
		return errors.New("cannot open local storage security boundary")
	}
	defer dir.Close()
	secured, err := openLocalSecurityHandle(syscall.Handle(dir.Fd()), name)
	if err != nil {
		return errors.New("cannot open local object for Windows ACL protection")
	}
	defer secured.Close()
	expected, err := file.Stat()
	actual, statErr := secured.Stat()
	if err != nil || statErr != nil || !actual.Mode().IsRegular() || !os.SameFile(expected, actual) {
		return errors.New("local object changed during Windows ACL protection")
	}
	if err = setLocalDACL(secured.Fd(), "D:P(A;;FA;;;"+sid+")"); err != nil {
		return err
	}
	return file.Chmod(0600)
}
