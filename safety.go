package main

import (
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"
)

// safeName accepts one file name that is ordinary on Windows. Names come from
// other people's shares and archives, so device names, alternate streams and
// names Windows silently rewrites are refused on every platform.
func safeName(name string) bool {
	if name == "" || name == "." || name == ".." || !utf8.ValidString(name) || utf8.RuneCountInString(name) > 240 ||
		strings.ContainsAny(name, `<>:"/\|?*`) || strings.HasSuffix(name, ".") || strings.HasSuffix(name, " ") || strings.IndexFunc(name, unicode.IsControl) >= 0 {
		return false
	}
	stem, _, _ := strings.Cut(strings.ToUpper(name), ".")
	stem = strings.TrimRight(stem, " ")
	switch stem {
	case "CON", "PRN", "AUX", "NUL", "CONIN$", "CONOUT$", "CLOCK$":
		return false
	}
	if r := []rune(stem); len(r) == 4 && (string(r[:3]) == "COM" || string(r[:3]) == "LPT") && strings.ContainsRune("0123456789¹²³", r[3]) {
		return false
	}
	return true
}

// safeRelative checks a slash-separated path that must stay inside its folder.
func safeRelative(path string) error {
	parts := strings.Split(path, "/")
	if len(path) > 4096 || len(parts) > 64 {
		return fmt.Errorf("Path is too long")
	}
	for _, p := range parts {
		if !safeName(p) {
			return fmt.Errorf("Unsafe file name: %q", path[:min(len(path), 120)])
		}
	}
	return nil
}
