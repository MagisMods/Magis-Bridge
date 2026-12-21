package main

import (
	"syscall"
	"time"
)

func waitExit(pid int, limit time.Duration) {
	for end := time.Now().Add(limit); time.Now().Before(end) && syscall.Kill(pid, 0) == nil; {
		time.Sleep(50 * time.Millisecond)
	}
}
