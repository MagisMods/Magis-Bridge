package main

import (
	"fmt"
	"net/http"
	"net/url"
	"strings"
)

func githubShortcut(raw string) (string, error) {
	u, err := url.Parse(strings.TrimSpace(raw))
	if err != nil || (u.Scheme != "http" && u.Scheme != "https") || !strings.EqualFold(u.Host, "github.com") || u.User != nil {
		return "", fmt.Errorf("Use a github.com repository or download URL")
	}
	parts := strings.Split(strings.Trim(u.Path, "/"), "/")
	if len(parts) < 2 || !repoPattern.MatchString(parts[0]+"/"+parts[1]) {
		return "", fmt.Errorf("Use a GitHub repository or download URL")
	}
	for _, part := range parts {
		if part == "." || part == ".." || strings.ContainsAny(part, "\\\\") {
			return "", fmt.Errorf("Invalid GitHub path")
		}
	}
	u.Scheme = "https"
	u.Host = "github.com"
	if len(parts) == 2 {
		u.Path = "/" + parts[0] + "/" + strings.TrimSuffix(parts[1], ".git") + "/releases/latest"
		u.RawPath = ""
		u.RawQuery = ""
		u.Fragment = ""
	}
	return u.String(), nil
}

func openGithubShortcut(w http.ResponseWriter, r *http.Request) {
	target, err := githubShortcut(r.FormValue("link"))
	if err != nil {
		http.Error(w, err.Error(), http.StatusBadRequest)
		return
	}
	if !visitRelease(target) {
		http.Error(w, "Could not open GitHub in your browser.", http.StatusInternalServerError)
		return
	}
	w.WriteHeader(http.StatusNoContent)
}
