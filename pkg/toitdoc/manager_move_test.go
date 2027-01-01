// Copyright (C) 2026 Toit contributors.
// Use of this source code is governed by an MIT-style license that can be
// found in the LICENSE file.

package toitdoc

import (
	"errors"
	"os"
	"path/filepath"
	"strings"
	"syscall"
	"testing"
)

func createSampleSourceTree(t *testing.T, from string) map[string]string {
	t.Helper()
	if err := os.MkdirAll(filepath.Join(from, "repo", "sub"), 0755); err != nil {
		t.Fatal(err)
	}
	files := map[string]string{
		"toitdoc.json":       "{}",
		"viewer_index.html":  "<html></html>",
		"repo/sub/file.toit": "hello",
	}
	for name, content := range files {
		if err := os.WriteFile(filepath.Join(from, name), []byte(content), 0644); err != nil {
			t.Fatal(err)
		}
	}
	// A link to its own parent. Following it would never end.
	if err := os.Symlink("..", filepath.Join(from, "repo", "sub", "loop")); err != nil {
		t.Fatal(err)
	}
	return files
}

func assertNoStagingLeftovers(t *testing.T, dir string) {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	for _, entry := range entries {
		if strings.HasPrefix(entry.Name(), ".tmp-") {
			t.Fatalf("leftover staging entry in %s: %s", dir, entry.Name())
		}
	}
}

// moveDirectory must also work when 'from' and 'to' are on different file
// systems, i.e. when os.Rename fails with EXDEV. That happens in production
// when the toitdoc cache is a mounted volume.
func TestMoveDirectoryAcrossFilesystems(t *testing.T) {
	base := t.TempDir()
	from := filepath.Join(base, "src")
	files := createSampleSourceTree(t, from)

	dstParent := filepath.Join(base, "cache", "pkg")
	to := filepath.Join(dstParent, "1.0.0")

	// Simulate EXDEV for the cross-device rename of 'from' -> 'to', while
	// verifying that the fallback stages into a sibling '.tmp-*' directory
	// inside dstParent and atomically renames it into 'to'.
	siblingRenameSeen := false
	renameFunc = func(oldpath, newpath string) error {
		if oldpath == from {
			return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: syscall.EXDEV}
		}
		if filepath.Dir(oldpath) != dstParent || !strings.HasPrefix(filepath.Base(oldpath), ".tmp-") {
			t.Errorf("expected sibling temp rename inside %s, got %s -> %s", dstParent, oldpath, newpath)
		}
		if newpath != to {
			t.Errorf("expected rename target %s, got %s", to, newpath)
		}
		siblingRenameSeen = true
		return os.Rename(oldpath, newpath)
	}
	defer func() { renameFunc = os.Rename }()

	cwd, _ := os.Getwd()
	if err := moveDirectory(from, to); err != nil {
		t.Fatalf("moveDirectory failed: %v", err)
	}
	if !siblingRenameSeen {
		t.Fatal("expected atomic sibling rename into destination")
	}

	for name, content := range files {
		got, err := os.ReadFile(filepath.Join(to, name))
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
	assertNoStagingLeftovers(t, dstParent)

	// The old fallback created a stray 'repo' directory in the working directory.
	if _, err := os.Stat(filepath.Join(cwd, "repo")); err == nil {
		os.RemoveAll(filepath.Join(cwd, "repo"))
		t.Fatal("moveDirectory polluted the working directory with a 'repo' entry")
	}
}

// If copyRecursive fails partway through an EXDEV fallback, neither a partial
// destination directory nor a leftover sibling temp directory may remain.
func TestMoveDirectoryCopyFailureLeavesNoPartialDestination(t *testing.T) {
	base := t.TempDir()
	from := filepath.Join(base, "src")
	createSampleSourceTree(t, from)

	dstParent := filepath.Join(base, "cache", "pkg")
	to := filepath.Join(dstParent, "1.0.0")

	renameFunc = func(oldpath, newpath string) error {
		return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: syscall.EXDEV}
	}
	defer func() { renameFunc = os.Rename }()

	boom := errors.New("simulated copy failure")
	copyRecursiveFunc = func(src, dst string) error {
		if err := os.WriteFile(filepath.Join(dst, "partial"), []byte("incomplete"), 0644); err != nil {
			return err
		}
		return boom
	}
	defer func() { copyRecursiveFunc = copyRecursive }()

	err := moveDirectory(from, to)
	if !errors.Is(err, boom) {
		t.Fatalf("expected %v, got %v", boom, err)
	}
	if _, err := os.Stat(to); !os.IsNotExist(err) {
		t.Fatalf("destination %s should not exist after copy failure: %v", to, err)
	}
	assertNoStagingLeftovers(t, dstParent)
	if _, err := os.Stat(from); err != nil {
		t.Fatalf("source directory should remain intact on copy failure: %v", err)
	}
}

// If removing the source directory fails after the destination was atomically
// renamed into place, the published destination must NOT be deleted.
func TestMoveDirectoryRemoveSourceFailurePreservesDestination(t *testing.T) {
	base := t.TempDir()
	from := filepath.Join(base, "src")
	files := createSampleSourceTree(t, from)

	dstParent := filepath.Join(base, "cache", "pkg")
	to := filepath.Join(dstParent, "1.0.0")

	renameFunc = func(oldpath, newpath string) error {
		if oldpath == from {
			return &os.LinkError{Op: "rename", Old: oldpath, New: newpath, Err: syscall.EXDEV}
		}
		return os.Rename(oldpath, newpath)
	}
	defer func() { renameFunc = os.Rename }()

	rmErr := errors.New("simulated remove failure")
	removeAllFunc = func(path string) error {
		if path != from {
			t.Errorf("unexpected RemoveAll path %s, want %s", path, from)
		}
		return rmErr
	}
	defer func() { removeAllFunc = os.RemoveAll }()

	err := moveDirectory(from, to)
	if !errors.Is(err, rmErr) {
		t.Fatalf("expected %v, got %v", rmErr, err)
	}
	for name, content := range files {
		got, err := os.ReadFile(filepath.Join(to, name))
		if err != nil {
			t.Fatalf("destination file %s was lost after source cleanup error: %v", name, err)
		}
		if string(got) != content {
			t.Fatalf("%s: got %q, want %q", name, got, content)
		}
	}
	assertNoStagingLeftovers(t, dstParent)
}

// Non-EXDEV rename errors must be returned directly without copying.
func TestMoveDirectoryNonEXDEVErrorDoesNotCopy(t *testing.T) {
	base := t.TempDir()
	from := filepath.Join(base, "src")
	createSampleSourceTree(t, from)

	dstParent := filepath.Join(base, "cache", "pkg")
	to := filepath.Join(dstParent, "1.0.0")

	permErr := &os.LinkError{Op: "rename", Old: from, New: to, Err: syscall.EACCES}
	renameFunc = func(oldpath, newpath string) error { return permErr }
	defer func() { renameFunc = os.Rename }()

	copyCalled := false
	copyRecursiveFunc = func(src, dst string) error {
		copyCalled = true
		return nil
	}
	defer func() { copyRecursiveFunc = copyRecursive }()

	err := moveDirectory(from, to)
	if !errors.Is(err, syscall.EACCES) {
		t.Fatalf("expected EACCES, got %v", err)
	}
	if copyCalled {
		t.Fatal("copyRecursive should not be called on non-EXDEV rename errors")
	}
	if _, err := os.Stat(to); !os.IsNotExist(err) {
		t.Fatalf("destination %s should not exist: %v", to, err)
	}
	assertNoStagingLeftovers(t, dstParent)
}

// Staging directories must live under <CachePath>/.tmp so moving them into
// <CachePath>/<pkg>/<version> stays on the same filesystem and uses a single
// atomic rename without hitting the copy fallback.
func TestCreateStagingDirUnderCachePath(t *testing.T) {
	cachePath := filepath.Join(t.TempDir(), "toitdocs-cache")

	tmpDir, err := createStagingDir(cachePath)
	if err != nil {
		t.Fatalf("createStagingDir failed: %v", err)
	}
	expectedParent := filepath.Join(cachePath, ".tmp")
	if filepath.Dir(tmpDir) != expectedParent {
		t.Fatalf("staging dir %s is not directly under %s", tmpDir, expectedParent)
	}
	if !strings.HasPrefix(filepath.Base(tmpDir), "pkg-") {
		t.Fatalf("unexpected staging dir basename: %s", filepath.Base(tmpDir))
	}

	files := createSampleSourceTree(t, tmpDir)

	copyCalled := false
	copyRecursiveFunc = func(src, dst string) error {
		copyCalled = true
		return copyRecursive(src, dst)
	}
	defer func() { copyRecursiveFunc = copyRecursive }()

	to := filepath.Join(cachePath, "github.com", "toitware", "pkg", "1.0.0")
	if err := moveDirectory(tmpDir, to); err != nil {
		t.Fatalf("moveDirectory from CachePath/.tmp failed: %v", err)
	}
	if copyCalled {
		t.Fatal("expected direct atomic rename within CachePath without copy fallback")
	}
	for name, content := range files {
		got, err := os.ReadFile(filepath.Join(to, name))
		if err != nil {
			t.Fatalf("missing %s in destination: %v", name, err)
		}
		if string(got) != content {
			t.Fatalf("%s: got %q, want %q", name, got, content)
		}
	}
	if _, err := os.Stat(tmpDir); !os.IsNotExist(err) {
		t.Fatalf("staging directory should have been moved: %v", err)
	}
}
