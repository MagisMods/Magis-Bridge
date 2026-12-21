package main

import (
	"golang.org/x/sys/windows"
	"os"
)

// markSparse lets pieces land in any order without Windows zero-filling the
// gap first. FAT and exFAT refuse, and the scheduler then stays near the front.
func markSparse(f *os.File) bool {
	const fsctlSetSparse = 0x900c4
	var n uint32
	return windows.DeviceIoControl(windows.Handle(f.Fd()), fsctlSetSparse, nil, 0, nil, 0, &n, nil) == nil
}
