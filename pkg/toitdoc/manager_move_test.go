// Copyright (C) 2026 Toit contributors.
// Use of this source code is governed by an MIT-style license that can be
// found in the LICENSE file.

package toitdoc

import (
	"io/ioutil"
	"os"
	"path/filepath"
	"syscall"
	"testing"
)

// moveDirectory must also work when 'from' and 'to' are on different file
// systems, i.e. when os.Rename fails with EXDEV. That happens in production
// when the toitdoc cache is a mounted volume.
func TestMoveDirectoryAcrossFilesystems(t *testing.T) {
	base, err := ioutil.TempDir("", "move-test")
	if err != nil {
		t.Fatal(err)
	}
	defer os.RemoveAll(base)

	from := filepath.Join(base, "src")
	if err := os.MkdirAll(filepath.Join(from, "repo", "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"toitdoc.json":       "{}",
		"viewer_index.html":  "<html></html>",
		"repo/sub/file.toit": "hello",
	}
	for name, content := range files {
		if err := ioutil.WriteFile(filepath.Join(from, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}

	// A link to its own parent. Following it would never end.
	if err := os.Symlink("..", filepath.Join(from, "repo", "sub", "loop")); err != nil {
		t.Fatal(err)
	}

	// Force the rename to fail as it would across file systems.
	renameFunc = func(string, string) error { return &os.LinkError{Op: "rename", Err: syscall.EXDEV} }
	defer func() { renameFunc = os.Rename }()

	cwd, _ := os.Getwd()
	to := filepath.Join(base, "dst")
	if err := moveDirectory(from, to); err != nil {
		t.Fatalf("moveDirectory failed: %v", err)
	}

	for name, content := range files {
		got, err := ioutil.ReadFile(filepath.Join(to, name))
		if err != nil {
			t.Fatalf("missing %s in destination: %v", name, err)
		}
		if string(got) != content {
			t.Fatalf("%s: got %q, want %q", name, got, content)
		}
	}
	if target, err := os.Readlink(filepath.Join(to, "repo", "sub", "loop")); err != nil || target != ".." {
		t.Fatalf("symbolic link wasn't copied as link: %q, %v", target, err)
	}
	if _, err := os.Stat(from); !os.IsNotExist(err) {
		t.Fatalf("source directory was not removed: %v", err)
	}
	// The old fallback created a stray 'repo' directory in the working directory.
	if _, err := os.Stat(filepath.Join(cwd, "repo")); err == nil {
		os.RemoveAll(filepath.Join(cwd, "repo"))
		t.Fatal("moveDirectory polluted the working directory with a 'repo' entry")
	}
}
