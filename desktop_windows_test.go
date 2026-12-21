//go:build windows

package main

import "testing"

func TestDesktopResourcePolicy(t *testing.T) {
	const host = "127.0.0.1:47380"
	for _, test := range []struct {
		resource string
		allowed  bool
	}{
		{"http://127.0.0.1:47380/", true},
		{"http://127.0.0.1:47380/api/media?token=abc", true},
		{"http://127.0.0.1:47381/", false},
		{"http://localhost:47380/", false},
		{"http://192.168.1.20:47380/", false},
		{"https://example.com/", false},
		{"file:///C:/Users/Public/document.html", false},
		{"http://127.0.0.1:47380@example.com/", false},
		{"http://example.com@127.0.0.1:47380/", false},
	} {
		if allowed := isLocalDesktopResource(test.resource, host); allowed != test.allowed {
			t.Errorf("%s allowed = %v, expected %v", test.resource, allowed, test.allowed)
		}
	}
}
