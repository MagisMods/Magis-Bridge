package main

import (
	"golang.org/x/sys/windows"
	"log"
	"unsafe"
)

// NOTIFYICONDATAW through the tooltip (V1 size).
type trayData struct {
	Size               uint32
	Window             uintptr
	ID, Flags, Message uint32
	Icon               uintptr
	Tip                [64]uint16
}

func setupTray(hwnd uintptr) (func(uint32, uintptr) bool, func()) {
	u := windows.NewLazySystemDLL("user32.dll")
	notify := windows.NewLazySystemDLL("shell32.dll").NewProc("Shell_NotifyIconW")
	name := windows.StringToUTF16Ptr("TaskbarCreated")
	created, _, _ := u.NewProc("RegisterWindowMessageW").Call(uintptr(unsafe.Pointer(name)))
	mod, _, _ := windows.NewLazySystemDLL("kernel32.dll").NewProc("GetModuleHandleW").Call(0)
	icon, _, _ := u.NewProc("LoadIconW").Call(mod, 1)
	if icon == 0 {
		icon, _, _ = u.NewProc("LoadIconW").Call(0, 32512)
	}
	d := trayData{Window: hwnd, ID: 1, Flags: 7, Message: 0x8051, Icon: icon}
	d.Size = uint32(unsafe.Sizeof(d))
	copy(d.Tip[:], windows.StringToUTF16("Magis Bridge · Right-click for Open or Exit"))
	send := func(op uintptr) bool { v, _, _ := notify.Call(op, uintptr(unsafe.Pointer(&d))); return v != 0 }
	active := false
	show := func() { u.NewProc("ShowWindow").Call(hwnd, 9); u.NewProc("SetForegroundWindow").Call(hwnd) }
	cleanup := func() {
		if active {
			send(2)
			active = false
		}
	}
	exiting := false
	handle := func(msg uint32, event uintptr) bool {
		if msg == 2 {
			cleanup()
		}
		if created != 0 && uintptr(msg) == created {
			active = send(0)
			if !active {
				log.Print("Tray registration after Explorer restart failed")
				show()
			}
			return false
		}
		if msg == 16 && !exiting {
			if !active {
				active = send(0)
			}
			if active {
				log.Print("Window hidden to tray")
				u.NewProc("ShowWindow").Call(hwnd, 0)
				return true
			}
			log.Print("Tray unavailable; allowing normal window close")
		}
		if msg != d.Message {
			return false
		}
		if event == 0x202 {
			show()
		}
		if event == 0x205 {
			menu, _, _ := u.NewProc("CreatePopupMenu").Call()
			if menu == 0 {
				show()
				return true
			}
			defer u.NewProc("DestroyMenu").Call(menu)
			items := append([]trayItem{{Label: "Open Magis Bridge", Run: show}}, trayItems()...)
			items = append(items, trayItem{Label: "Exit and stop transfers", Run: func() {
				exiting = true
				u.NewProc("PostMessageW").Call(hwnd, 16, 0, 0)
			}})
			for i, x := range items {
				flags := uintptr(0)
				if x.Checked {
					flags |= 8
				}
				if x.Run == nil {
					flags |= 3
				}
				if i == 1 || i == len(items)-1 {
					u.NewProc("AppendMenuW").Call(menu, 0x800, 0, 0)
				}
				u.NewProc("AppendMenuW").Call(menu, flags, uintptr(i+1), uintptr(unsafe.Pointer(windows.StringToUTF16Ptr(x.Label))))
			}
			var pt struct{ X, Y int32 }
			u.NewProc("GetCursorPos").Call(uintptr(unsafe.Pointer(&pt)))
			u.NewProc("SetForegroundWindow").Call(hwnd)
			action, _, _ := u.NewProc("TrackPopupMenu").Call(menu, 0x102, uintptr(pt.X), uintptr(pt.Y), 0, hwnd, 0)
			if i := int(action) - 1; i >= 0 && i < len(items) && items[i].Run != nil {
				items[i].Run()
			}
		}
		return true
	}
	active = send(0)
	if active {
		log.Print("Tray icon registered")
	} else {
		log.Print("Tray icon registration failed")
	}
	return handle, cleanup
}
func init() {
	visitRelease = func(url string) bool {
		return windows.ShellExecute(0, windows.StringToUTF16Ptr("open"), windows.StringToUTF16Ptr(url), nil, nil, 1) == nil
	}
}

func init() {
	diskAvailable = func(dir string) (uint64, bool) {
		path, e := windows.UTF16PtrFromString(dir)
		if e != nil {
			return 0, false
		}
		var available uint64
		e = windows.GetDiskFreeSpaceEx(path, &available, nil, nil)
		return available, e == nil
	}
}

func init() {
	openFolder = func(dir string) bool {
		return windows.ShellExecute(0, windows.StringToUTF16Ptr("explore"), windows.StringToUTF16Ptr(dir), nil, nil, 1) == nil
	}
	keepAwake = func() {
		// ES_SYSTEM_REQUIRED resets the idle timer once. The display may sleep.
		windows.NewLazySystemDLL("kernel32.dll").NewProc("SetThreadExecutionState").Call(1)
	}
}
