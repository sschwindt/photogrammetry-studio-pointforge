package main

import (
	"errors"
	"fmt"
	"os"
	"os/exec"
	"runtime"
	"syscall"
	"unsafe"
)

func hideChildConsole(cmd *exec.Cmd) {
	cmd.SysProcAttr = &syscall.SysProcAttr{HideWindow: true, CreationFlags: 0x08000000}
}

var lockFileEx = syscall.NewLazyDLL("kernel32.dll").NewProc("LockFileEx")

var (
	desktopAdvapi                    = syscall.NewLazyDLL("advapi32.dll")
	convertDesktopSecurityDescriptor = desktopAdvapi.NewProc("ConvertStringSecurityDescriptorToSecurityDescriptorW")
	setDesktopFileSecurity           = desktopAdvapi.NewProc("SetFileSecurityW")
)

func ensurePrivateSessionDir(dir string) error {
	process, err := syscall.GetCurrentProcess()
	if err != nil {
		return err
	}
	var token syscall.Token
	if err := syscall.OpenProcessToken(process, syscall.TOKEN_QUERY, &token); err != nil {
		return err
	}
	defer token.Close()
	user, err := token.GetTokenUser()
	if err != nil {
		return err
	}
	sid, err := user.User.Sid.String()
	if err != nil {
		return err
	}
	// Give only this account and SYSTEM full control. Child files inherit the ACL.
	sddl, err := syscall.UTF16PtrFromString("D:P(A;OICI;FA;;;" + sid + ")(A;OICI;FA;;;SY)")
	if err != nil {
		return err
	}
	var descriptor uintptr
	result, _, callErr := convertDesktopSecurityDescriptor.Call(uintptr(unsafe.Pointer(sddl)), 1, uintptr(unsafe.Pointer(&descriptor)), 0)
	if result == 0 {
		return callErr
	}
	defer syscall.LocalFree(syscall.Handle(descriptor))
	path, err := syscall.UTF16PtrFromString(dir)
	if err != nil {
		return err
	}
	attributes := syscall.SecurityAttributes{SecurityDescriptor: descriptor}
	attributes.Length = uint32(unsafe.Sizeof(attributes))
	if err := syscall.CreateDirectory(path, &attributes); !errors.Is(err, syscall.ERROR_ALREADY_EXISTS) {
		return err
	}
	info, err := os.Lstat(dir)
	if err != nil {
		return err
	}
	if !info.IsDir() || info.Sys().(*syscall.Win32FileAttributeData).FileAttributes&syscall.FILE_ATTRIBUTE_REPARSE_POINT != 0 {
		return fmt.Errorf("Pointforge session path must be a directory: %s", dir)
	}
	const protectedDACL = 0x80000004 // DACL_SECURITY_INFORMATION | PROTECTED_DACL_SECURITY_INFORMATION
	result, _, callErr = setDesktopFileSecurity.Call(uintptr(unsafe.Pointer(path)), protectedDACL, descriptor)
	if result == 0 {
		return callErr
	}
	return nil
}

func tryWorkspaceLock(file *os.File) (bool, error) {
	const (
		lockfileFailImmediately = 0x00000001
		lockfileExclusiveLock   = 0x00000002
		errorLockViolation      = syscall.Errno(33)
	)
	var overlap syscall.Overlapped
	result, _, err := lockFileEx.Call(file.Fd(), lockfileFailImmediately|lockfileExclusiveLock, 0, 1, 0, uintptr(unsafe.Pointer(&overlap)))
	runtime.KeepAlive(&overlap)
	runtime.KeepAlive(file)
	if result != 0 {
		return true, nil
	}
	if errors.Is(err, errorLockViolation) {
		return false, nil
	}
	return false, err
}
