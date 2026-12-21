package main

import (
	"log"
	"os"
	"path/filepath"
)

func startupLogPath() string {
	base, err := os.UserCacheDir()
	if err != nil {
		return "(unavailable)"
	}
	return filepath.Join(base, "MagisBridge", "startup.log")
}

func initStartupLog() {
	path := startupLogPath()
	if path == "(unavailable)" {
		return
	}
	if os.MkdirAll(filepath.Dir(path), 0700) != nil {
		return
	}
	if info, err := os.Stat(path); err == nil && info.Size() > 1024*1024 {
		_ = os.Remove(path + ".previous")
		_ = os.Rename(path, path+".previous")
	}
	f, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_APPEND, 0600)
	if err != nil {
		return
	}
	log.SetOutput(f)
	log.Print("Starting Magis Bridge")
}
