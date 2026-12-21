package main

import (
	"context"
	"fmt"
	"golang.org/x/sys/windows"
	"log"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync/atomic"
	"time"
	"unsafe"
)

// Activation is posted to the window thread. Requests made during WebView2
// startup are retained until the window is ready.
const activateWindowMessage = 0x8052

var activationPending atomic.Bool
var activationAck windows.Handle

func requestWindowActivation() {
	activationPending.Store(true)
	if hwnd := ownerWindow.Load(); hwnd != 0 {
		ok, _, err := windows.NewLazySystemDLL("user32.dll").NewProc("PostMessageW").Call(hwnd, activateWindowMessage, 0, 0)
		if ok == 0 {
			log.Printf("Post activation: %v", err)
		}
	}
}

func activateWindow(hwnd uintptr) {
	user := windows.NewLazySystemDLL("user32.dll")
	iconic, _, _ := user.NewProc("IsIconic").Call(hwnd)
	if iconic != 0 {
		user.NewProc("ShowWindow").Call(hwnd, 9)
	} else {
		user.NewProc("ShowWindow").Call(hwnd, 5)
	}
	user.NewProc("BringWindowToTop").Call(hwnd)
	focused, _, _ := user.NewProc("SetForegroundWindow").Call(hwnd)
	if focused == 0 {
		// Windows may restrict foreground activation. Flash the taskbar button.
		type flashInfo struct {
			Size                  uint32
			Window                uintptr
			Flags, Count, Timeout uint32
		}
		info := flashInfo{Window: hwnd, Flags: 3, Count: 3}
		info.Size = uint32(unsafe.Sizeof(info))
		user.NewProc("FlashWindowEx").Call(uintptr(unsafe.Pointer(&info)))
	}
	activationPending.Store(false)
	if activationAck != 0 {
		windows.SetEvent(activationAck)
	}
	log.Print("Window activation handled")
}

// CreateEvent returns a valid handle together with ERROR_ALREADY_EXISTS
// when another instance created the named event first.
func openActivationEvent(name string) (windows.Handle, error) {
	handle, err := windows.CreateEvent(nil, 0, 0, windows.StringToUTF16Ptr(name))
	if handle != 0 && (err == nil || err == windows.ERROR_ALREADY_EXISTS) {
		return handle, nil
	}
	if err == nil {
		err = fmt.Errorf("CreateEvent returned a null handle")
	}
	return handle, err
}

// Named objects are scoped to the interactive Windows session.
func claimInstance() bool {
	event, err := openActivationEvent("Local\\MagisBridge.Show.v1")
	if err != nil {
		reportStartupError("Could not create the activation event.")
		return false
	}
	ack, err := openActivationEvent("Local\\MagisBridge.Activated.v2")
	if err != nil {
		windows.CloseHandle(event)
		reportStartupError("Could not create the activation acknowledgement.")
		return false
	}
	mutex, err := windows.CreateMutex(nil, false, windows.StringToUTF16Ptr("Local\\MagisBridge.Instance.v1"))
	if err == windows.ERROR_ALREADY_EXISTS {
		if mutex != 0 {
			windows.CloseHandle(mutex)
		}
		windows.ResetEvent(ack)
		if e := windows.SetEvent(event); e != nil {
			log.Printf("Signal existing instance: %v", e)
		}
		result, waitErr := windows.WaitForSingleObject(ack, 15000)
		windows.CloseHandle(event)
		windows.CloseHandle(ack)
		if waitErr != nil || result != windows.WAIT_OBJECT_0 {
			reportStartupError("Magis Bridge is already running but did not respond. Check the system tray. If it remains hidden, close the older Magis Bridge process in Task Manager and launch this build again.")
		}
		return false
	}
	if err != nil {
		windows.CloseHandle(event)
		windows.CloseHandle(ack)
		reportStartupError("Could not create the single-instance lock.")
		return false
	}
	activationAck = ack
	log.Print("Primary instance acquired")
	// Keep the handles open for the lifetime of this process.
	go func() {
		for {
			result, err := windows.WaitForSingleObject(event, windows.INFINITE)
			if err != nil || result != windows.WAIT_OBJECT_0 {
				log.Printf("Activation listener stopped: %v", err)
				return
			}
			requestWindowActivation()
			go resumeOnRelaunch()
		}
	}()
	return true
}

func resumeOnRelaunch() {
	if !relaunching.CompareAndSwap(false, true) {
		return
	}
	defer relaunching.Store(false)
	// Queue entries go back to waiting and start again by themselves.
	queue.Lock()
	for _, j := range queue.jobs {
		j.stop()
	}
	queue.Unlock()
	nativeJob.Lock()
	if nativeJob.Cancel == nil {
		nativeJob.Unlock()
		return
	}
	raw, dst, reuse, gen := nativeJob.raw, nativeJob.destination, nativeJob.reusePath, nativeJob.generation
	nativeJob.Status.Phase = "Reconnecting"
	nativeJob.Cancel()
	nativeJob.Unlock()
	// Wait until the old worker closes its partial file before starting again.
	for {
		nativeJob.Lock()
		busy := nativeJob.Cancel != nil
		same := nativeJob.generation == gen
		phase := nativeJob.Status.Phase
		nativeJob.Unlock()
		if !same {
			return
		}
		if !busy {
			if phase == "Completed" {
				return
			}
			break
		}
		time.Sleep(50 * time.Millisecond)
	}
	values := url.Values{"link": {raw}, "dst": {dst}, "reuse": {reuse}}
	req := httptest.NewRequest("POST", "/native-start", strings.NewReader(values.Encode())).WithContext(context.Background())
	req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	// Start through the same verified resume path used by the UI.
	nativeAPI(httptest.NewRecorder(), req, "native-start")
}
