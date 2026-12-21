package main

import (
	"net/http/httptest"
	"os"
	"runtime"
	"strings"
	"testing"
)

func TestTermsAcceptance(t *testing.T) {
	dir := t.TempDir()
	if runtime.GOOS == "windows" {
		t.Setenv("APPDATA", dir)
	} else {
		t.Setenv("XDG_CONFIG_HOME", dir)
	}
	if termsAccepted() {
		t.Fatal("unexpected prior acceptance")
	}
	status := httptest.NewRecorder()
	termsAction(status, "terms-status")
	if status.Body.String() != "required" {
		t.Fatal(status.Body.String())
	}
	accept := httptest.NewRecorder()
	termsAction(accept, "terms-accept")
	if accept.Code != 200 || !termsAccepted() {
		t.Fatal("acceptance not saved")
	}
	path, err := termsPath()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, []byte("older-version\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if termsAccepted() {
		t.Fatal("old version should require acceptance")
	}
	if !strings.Contains(accept.Body.String(), "accepted") {
		t.Fatal(accept.Body.String())
	}
}
