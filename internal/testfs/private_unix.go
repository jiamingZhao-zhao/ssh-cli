//go:build !windows

// Package testfs provides platform-aware test assertions for managed files.
package testfs

import (
	"os"
	"testing"
)

func AssertPrivateFile(t testing.TB, path string) {
	t.Helper()
	info, err := os.Stat(path)
	if err != nil {
		t.Fatal(err)
	}
	if !info.Mode().IsRegular() || info.Mode().Perm() != 0o600 {
		t.Fatalf("%s: mode=%v; want regular file with mode 0600", path, info.Mode())
	}
}
