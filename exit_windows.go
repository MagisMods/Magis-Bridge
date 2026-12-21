package main

import (
	"golang.org/x/sys/windows"
	"time"
)

func waitExit(pid int, limit time.Duration) {
	h, e := windows.OpenProcess(windows.SYNCHRONIZE, false, uint32(pid))
	if e != nil {
		return
	}
	defer windows.CloseHandle(h)
	windows.WaitForSingleObject(h, uint32(limit.Milliseconds()))
}
