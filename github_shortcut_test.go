package main

import "testing"

func TestGithubShortcut(t *testing.T) {
	cases := []struct{ raw, want string }{
		{"http://github.com/owner/repo", "https://github.com/owner/repo/releases/latest"},
		{"https://github.com/owner/repo/releases/download/v1/file.zip", "https://github.com/owner/repo/releases/download/v1/file.zip"},
		{"https://github.com.evil.test/owner/repo", ""},
		{"https://user@github.com/owner/repo", ""},
		{"file://github.com/owner/repo", ""},
		{"https://github.com/owner", ""},
	}
	for _, c := range cases {
		got, err := githubShortcut(c.raw)
		if c.want == "" {
			if err == nil {
				t.Errorf("accepted %q", c.raw)
			}
			continue
		}
		if err != nil || got != c.want {
			t.Errorf("%q: got %q, %v", c.raw, got, err)
		}
	}
}
