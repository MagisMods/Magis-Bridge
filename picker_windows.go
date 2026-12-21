package main

import (
	"fmt"
	"golang.org/x/sys/windows"
	"runtime"
	"sync/atomic"
	"syscall"
	"unsafe"
)

var ownerWindow atomic.Uintptr

type shellObject struct{ table *[27]uintptr }

//go:uintptrescapes
func (o *shellObject) invoke(slot int, arg uintptr) uint32 {
	r, _, _ := syscall.SyscallN(o.table[slot], uintptr(unsafe.Pointer(o)), arg)
	return uint32(r)
}
func (o *shellObject) release() { syscall.SyscallN(o.table[2], uintptr(unsafe.Pointer(o))) }
func choosePath(typ, _ string) ([]byte, error) {
	runtime.LockOSThread()
	defer runtime.UnlockOSThread()
	if e := windows.CoInitializeEx(0, 2); e != nil && e != syscall.Errno(1) {
		return nil, e
	}
	defer windows.CoUninitialize()
	cls, _ := windows.GUIDFromString("{DC1C5A9C-E88A-4DDE-A5A1-60F82A20AEF7}")
	iid, _ := windows.GUIDFromString("{D57C7288-D4AD-4768-BE02-9D969532D960}")
	var dialog, item *shellObject
	fail := fmt.Errorf("Windows file dialog unavailable")
	hr, _, _ := windows.NewLazySystemDLL("ole32.dll").NewProc("CoCreateInstance").Call(uintptr(unsafe.Pointer(&cls)), 0, 1, uintptr(unsafe.Pointer(&iid)), uintptr(unsafe.Pointer(&dialog)))
	if uint32(hr) != 0 || dialog == nil {
		return nil, fail
	}
	defer dialog.release()
	var flags uint32
	if dialog.invoke(10, uintptr(unsafe.Pointer(&flags))) != 0 {
		return nil, fail
	}
	flags |= 0x40 | 0x800
	if typ == "FolderBrowserDialog" {
		flags |= 0x20
	}
	if dialog.invoke(9, uintptr(flags)) != 0 {
		return nil, fail
	}
	result := dialog.invoke(3, ownerWindow.Load())
	if result == 0x800704c7 {
		return nil, nil
	}
	if result != 0 || dialog.invoke(20, uintptr(unsafe.Pointer(&item))) != 0 || item == nil {
		return nil, fail
	}
	defer item.release()
	var name *uint16
	hr, _, _ = syscall.SyscallN(item.table[5], uintptr(unsafe.Pointer(item)), 0x80058000, uintptr(unsafe.Pointer(&name)))
	if uint32(hr) != 0 || name == nil {
		return nil, fail
	}
	defer windows.CoTaskMemFree(unsafe.Pointer(name))
	return []byte(windows.UTF16PtrToString(name)), nil
}
