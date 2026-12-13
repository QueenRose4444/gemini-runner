//go:build windows

package main

import (
	"errors"
	"fmt"
	"syscall"
	"unsafe"
)

// registryPath is the user PATH: the Path value under HKEY_CURRENT_USER\Environment.
type registryPath struct{}

func newUserPathStore() userPathStore { return registryPath{} }

const (
	envKey      = `Environment`
	pathValue   = `Path`
	hwndBroad   = 0xffff
	wmSettingCh = 0x001A
	smtoAbort   = 0x0002
)

var (
	advapi32          = syscall.NewLazyDLL("advapi32.dll")
	procRegSetValueEx = advapi32.NewProc("RegSetValueExW")
	user32            = syscall.NewLazyDLL("user32.dll")
	procSendTimeout   = user32.NewProc("SendMessageTimeoutW")
)

func openEnvKey(access uint32) (syscall.Handle, error) {
	k, err := syscall.UTF16PtrFromString(envKey)
	if err != nil {
		return 0, err
	}
	var h syscall.Handle
	if err := syscall.RegOpenKeyEx(syscall.HKEY_CURRENT_USER, k, 0, access, &h); err != nil {
		return 0, err
	}
	return h, nil
}

func (registryPath) Read() (string, uint32, bool, error) {
	h, err := openEnvKey(syscall.KEY_QUERY_VALUE)
	if err != nil {
		return "", 0, false, err
	}
	defer syscall.RegCloseKey(h)
	name, _ := syscall.UTF16PtrFromString(pathValue)
	var typ, n uint32
	if err := syscall.RegQueryValueEx(h, name, nil, &typ, nil, &n); err != nil {
		if errors.Is(err, syscall.ERROR_FILE_NOT_FOUND) {
			return "", 0, false, nil
		}
		return "", 0, false, err
	}
	if typ != regSZ && typ != regExpandSZ {
		return "", 0, false, fmt.Errorf("the Path value has registry type %d, not text", typ)
	}
	buf := make([]uint16, n/2+1)
	n = uint32(len(buf)) * 2
	if err := syscall.RegQueryValueEx(h, name, nil, &typ, (*byte)(unsafe.Pointer(&buf[0])), &n); err != nil {
		return "", 0, false, err
	}
	return syscall.UTF16ToString(buf), typ, true, nil
}

func (registryPath) Write(value string, typ uint32) error {
	if typ != regSZ && typ != regExpandSZ {
		return fmt.Errorf("refusing to write registry type %d", typ)
	}
	h, err := openEnvKey(syscall.KEY_SET_VALUE)
	if err != nil {
		return err
	}
	defer syscall.RegCloseKey(h)
	name, _ := syscall.UTF16PtrFromString(pathValue)
	data, err := syscall.UTF16FromString(value) // ends with a NUL
	if err != nil {
		return err
	}
	r, _, _ := procRegSetValueEx.Call(uintptr(h), uintptr(unsafe.Pointer(name)), 0, uintptr(typ),
		uintptr(unsafe.Pointer(&data[0])), uintptr(len(data)*2))
	if r != 0 {
		return syscall.Errno(r)
	}
	broadcastEnvChange()
	return nil
}

// broadcastEnvChange tells running programs (Explorer, new terminals) that the
// environment changed, as setting a variable in System Properties does.
func broadcastEnvChange() {
	arg, _ := syscall.UTF16PtrFromString(envKey)
	var result uintptr
	procSendTimeout.Call(hwndBroad, wmSettingCh, 0, uintptr(unsafe.Pointer(arg)), smtoAbort, 3000, uintptr(unsafe.Pointer(&result)))
}
