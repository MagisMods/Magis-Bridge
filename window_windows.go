package main

import (
	"encoding/json"
	"os"
	"path/filepath"

	"golang.org/x/sys/windows"
	"unsafe"
)

type windowRect struct{ Left, Top, Right, Bottom int32 }

func windowPath() string {
	d, e := os.UserConfigDir()
	if e != nil {
		return ""
	}
	return filepath.Join(d, "MagisBridge", "window.json")
}

// saveWindow remembers the normal size and position, not a maximized one.
func saveWindow(hwnd uintptr) {
	u := windows.NewLazySystemDLL("user32.dll")
	iconic, _, _ := u.NewProc("IsIconic").Call(hwnd)
	zoomed, _, _ := u.NewProc("IsZoomed").Call(hwnd)
	var r windowRect
	ok, _, _ := u.NewProc("GetWindowRect").Call(hwnd, uintptr(unsafe.Pointer(&r)))
	if iconic != 0 || zoomed != 0 || ok == 0 || windowPath() == "" {
		return
	}
	b, _ := json.Marshal(r)
	writeAtomic(windowPath(), b)
}

// savedWindow returns the last rectangle only if it is a sensible size and its
// title bar is still on a connected screen.
func savedWindow() (r windowRect, ok bool) {
	if json.Unmarshal(smallFile(windowPath(), 1024), &r) != nil || r.Right-r.Left < 640 || r.Bottom-r.Top < 480 || r.Right-r.Left > 16000 || r.Bottom-r.Top > 16000 {
		return r, false
	}
	top := windowRect{r.Left + 60, r.Top + 4, r.Right - 60, r.Top + 30}
	hit, _, _ := windows.NewLazySystemDLL("user32.dll").NewProc("MonitorFromRect").Call(uintptr(unsafe.Pointer(&top)), 0)
	return r, hit != 0
}
