package main

import (
	"context"
	"net/http/httptest"
	"os"
	"testing"
	"time"
)

func TestStopAndDelete(t *testing.T) {
	dir := t.TempDir()
	partial := dir + "/file.partial"
	saved := dir + "/finished"
	os.WriteFile(partial, []byte("partial"), 0600)
	os.WriteFile(saved, []byte("keep"), 0600)
	i, _ := os.Stat(partial)
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	nativeJob.Cancel = cancel
	nativeJob.partial = partial
	nativeJob.identity = i
	action := func(a string) int {
		w := httptest.NewRecorder()
		nativeAPI(w, httptest.NewRequest("POST", "/", nil), a)
		return w.Code
	}
	if action("native-delete") != 409 {
		t.Fatal("deleted active download")
	}
	if action("native-stop") != 200 {
		t.Fatal("stop failed")
	}
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("still running")
	}
	nativeJob.Cancel = nil
	if _, e := os.Stat(partial); e != nil {
		t.Fatal("stop lost progress")
	}
	if action("native-delete") != 200 {
		t.Fatal("delete failed")
	}
	if _, e := os.Stat(partial); !os.IsNotExist(e) {
		t.Fatal("partial still there")
	}
	if b, _ := os.ReadFile(saved); string(b) != "keep" {
		t.Fatal("saved file changed")
	}
}
