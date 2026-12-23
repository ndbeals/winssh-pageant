package pageant

import (
	"bytes"
	"fmt"
	"unsafe"

	"golang.org/x/sys/windows"
)

var (
	procGetUserNameExA = windows.NewLazySystemDLL("secur32.dll").NewProc("GetUserNameExA")
	procGetUserNameA   = windows.NewLazySystemDLL("advapi32.dll").NewProc("GetUserNameA")
)

// pipeUsername returns the user name PuTTY puts in the pipe name, found the way PuTTY's
// get_username finds it: the user principal name up to the "@", or if there is none, the local
// user name. PuTTY uses the ANSI functions, using them too gets us the same characters.
func pipeUsername() (string, error) {
	buf := make([]byte, 1025)
	size := uint32(len(buf))
	ok, _, _ := procGetUserNameExA.Call(windows.NameUserPrincipal,
		uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	// GetUserNameExA returns a BOOLEAN, only the low byte means anything
	if byte(ok) != 0 {
		return fromANSI(principalUser(cString(buf)))
	}

	size = uint32(len(buf))
	ok, _, err := procGetUserNameA.Call(uintptr(unsafe.Pointer(&buf[0])), uintptr(unsafe.Pointer(&size)))
	if ok == 0 {
		return "", fmt.Errorf("GetUserName: %w", err)
	}
	return fromANSI(cString(buf))
}

func cString(b []byte) []byte {
	if i := bytes.IndexByte(b, 0); i >= 0 {
		return b[:i]
	}
	return b
}

// fromANSI converts from the system's ANSI code page.
func fromANSI(b []byte) (string, error) {
	const codePageANSI = 0
	if len(b) == 0 {
		return "", nil
	}

	wide := make([]uint16, len(b))
	n, err := windows.MultiByteToWideChar(codePageANSI, 0, &b[0], int32(len(b)), &wide[0], int32(len(wide)))
	if err != nil {
		return "", fmt.Errorf("MultiByteToWideChar: %w", err)
	}
	return windows.UTF16ToString(wide[:n]), nil
}
