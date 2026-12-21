package main

import (
	"unsafe"

	"golang.org/x/sys/windows"
)

// Windows 11 may slow down programs whose window is hidden. During a transfer
// that is switched off, so background speed stays the same. When hidden and
// idle, efficiency mode is asked for instead.
func init() {
	k := windows.NewLazySystemDLL("kernel32.dll")
	info, class := k.NewProc("SetProcessInformation"), k.NewProc("SetPriorityClass")
	setPower = func(mode powerMode) {
		const speed, timers = 1, 4
		state := struct{ Version, Control, State uint32 }{Version: 1}
		priority := uintptr(windows.NORMAL_PRIORITY_CLASS)
		switch mode {
		case powerBusy:
			state.Control = speed | timers
		case powerQuiet:
			state.Control, state.State = speed|timers, speed|timers
			priority = uintptr(windows.IDLE_PRIORITY_CLASS)
		}
		class.Call(uintptr(windows.CurrentProcess()), priority)
		if info.Find() == nil { // Windows 10 1709 and later; harmless if refused
			info.Call(uintptr(windows.CurrentProcess()), 4, uintptr(unsafe.Pointer(&state)), unsafe.Sizeof(state))
		}
	}
}
