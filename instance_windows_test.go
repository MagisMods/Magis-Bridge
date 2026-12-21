//go:build windows

package main

import (
	"fmt"
	"os"
	"testing"
	"time"

	"golang.org/x/sys/windows"
)

func TestNamedActivationEventReuse(t *testing.T) {
	name := fmt.Sprintf("Local\\MagisBridge.Test.%d.%d", os.Getpid(), time.Now().UnixNano())
	first, err := openActivationEvent(name)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(first)
	second, err := openActivationEvent(name)
	if err != nil {
		t.Fatal(err)
	}
	defer windows.CloseHandle(second)
	if err := windows.SetEvent(second); err != nil {
		t.Fatal(err)
	}
	result, err := windows.WaitForSingleObject(first, 1000)
	if err != nil || result != windows.WAIT_OBJECT_0 {
		t.Fatalf("reopened event did not signal original: result=%d err=%v", result, err)
	}
}
