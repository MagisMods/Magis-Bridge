package main

import (
	wv "github.com/jchv/go-webview2"
	"golang.org/x/sys/windows"
	"log"
	"net/url"
	"os"
	"path/filepath"
	"runtime"
	"strconv"
	"strings"
	"syscall"
	"unsafe"
)

func init() { runtime.LockOSThread() }
func desktop(address string) {
	user := windows.NewLazySystemDLL("user32.dll")
	if proc := user.NewProc("SetThreadDpiAwarenessContext"); proc.Find() == nil {
		proc.Call(^uintptr(3))
	}
	type rect struct{ left, top, right, bottom int32 }
	type monitor struct {
		size         uint32
		screen, work rect
		flags        uint32
	}
	var m monitor
	m.size = uint32(unsafe.Sizeof(m))
	var pos struct{ x, y int32 }
	user.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&pos)))
	mon, _, _ := user.NewProc("MonitorFromPoint").Call(uintptr(uint32(pos.x))|uintptr(uint32(pos.y))<<32, 2)
	ok, _, _ := user.NewProc("GetMonitorInfoW").Call(mon, uintptr(unsafe.Pointer(&m)))
	if ok == 0 {
		m.work = rect{0, 0, 1280, 720}
	}
	width, height := int(m.work.right-m.work.left), int(m.work.bottom-m.work.top)
	dx, dy := uint32(96), uint32(96)
	windows.NewLazySystemDLL("shcore.dll").NewProc("GetDpiForMonitor").Call(mon, 0, uintptr(unsafe.Pointer(&dx)), uintptr(unsafe.Pointer(&dy)))
	w0, h0 := min(width*96/100, 1400*int(dx)/96), min(height*95/100, 880*int(dy)/96)
	d, _ := os.UserCacheDir()
	view := wv.NewWithOptions(wv.WebViewOptions{AutoFocus: true, DataPath: filepath.Join(d, "MagisSend", "UI"), WindowOptions: wv.WindowOptions{Title: "Magis Bridge", IconId: 1, Width: uint(w0), Height: uint(h0)}})
	if view == nil {
		reportStartupError("WebView2 could not start. Install or repair Microsoft Edge WebView2 Runtime, then reopen Magis Bridge.")
		return
	}
	defer view.Destroy()
	hwnd := uintptr(view.Window())

	dark := uint32(1)
	windows.NewLazySystemDLL("dwmapi.dll").NewProc("DwmSetWindowAttribute").Call(hwnd, 20, uintptr(unsafe.Pointer(&dark)), 4)
	user.NewProc("SetWindowPos").Call(hwnd, 0, uintptr(int(m.work.left)+(width-w0)/2), uintptr(int(m.work.top)+(height-h0)/2), uintptr(w0), uintptr(h0), 4)
	if r, ok := savedWindow(); ok {
		user.NewProc("SetWindowPos").Call(hwnd, 0, uintptr(r.Left), uintptr(r.Top), uintptr(r.Right-r.Left), uintptr(r.Bottom-r.Top), 4)
	}
	set := user.NewProc("SetWindowLongPtrW")
	call := user.NewProc("CallWindowProcW")
	tray, cleanupTray := setupTray(hwnd)
	defer cleanupTray()
	var old uintptr
	cb := syscall.NewCallback(func(h uintptr, m uint32, w, l uintptr) uintptr {
		if m == activateWindowMessage {
			activateWindow(h)
			return 0
		}
		if m == 0x02e0 {
			box := (*rect)(unsafe.Pointer(l))
			user.NewProc("SetWindowPos").Call(h, 0, uintptr(box.left), uintptr(box.top), uintptr(box.right-box.left), uintptr(box.bottom-box.top), 20)
			return 0
		}
		if m == 0x18 || m == 5 { // shown or hidden, minimized or restored
			hidden := m == 0x18 && w == 0 || m == 5 && w == 1
			if windowHidden.Swap(hidden) != hidden {
				view.Eval("window.setAsleep&&setAsleep(" + strconv.FormatBool(hidden) + ")")
			}
		}
		if m == 0x232 || m == 16 { // finished moving or resizing, or closing
			saveWindow(h)
		}
		if tray(m, l) {
			return 0
		}
		v, _, _ := call.Call(old, h, uintptr(m), w, l)
		return v
	})
	var setErr error
	old, _, setErr = set.Call(hwnd, ^uintptr(3), cb)
	if old == 0 {
		log.Printf("Window subclass failed: %v", setErr)
		reportStartupError("Could not initialize the Magis Bridge window.")
		return
	}
	ownerWindow.Store(hwnd)
	defer ownerWindow.Store(0)
	log.Print("Desktop window ready")
	go reportHealthy()
	if activationPending.Load() {
		requestWindowActivation()
	}
	user.NewProc("ShowWindow").Call(hwnd, 5)
	view.Navigate(address)
	view.Run()
}
func openTailscale(address string) {
	u, e := url.Parse(address)
	if e != nil || u.Scheme != "https" || u.User != nil || !(u.Hostname() == "tailscale.com" || strings.HasSuffix(u.Hostname(), ".tailscale.com")) {
		return
	}
	windows.ShellExecute(0, windows.StringToUTF16Ptr("open"), windows.StringToUTF16Ptr(address), nil, nil, 1)
}

func reportStartupError(message string) {
	log.Print(message)
	windows.MessageBox(0, windows.StringToUTF16Ptr(message+"\n\nStartup log: "+startupLogPath()), windows.StringToUTF16Ptr("Magis Bridge"), 16)
}
