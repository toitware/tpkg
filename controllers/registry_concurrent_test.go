// Copyright (C) 2026 Toit contributors.
// Use of this source code is governed by an MIT-style license that can be
// found in the LICENSE file.

package controllers

import (
	"context"
	"io/ioutil"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-git/go-git/v5"
	"github.com/go-git/go-git/v5/plumbing"
	"github.com/go-git/go-git/v5/plumbing/object"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

// advanceBranch adds a commit to the registry's branch through a separate
// clone, simulating a competing registration that pushed first.
func advanceBranch(t *testing.T, registry *registry) {
	dir, err := ioutil.TempDir("", "competing")
	require.NoError(t, err)
	defer os.RemoveAll(dir)

	branch := plumbing.NewBranchReferenceName(registry.remoteRegistryConfig.Branch)
	repo, err := git.PlainClone(dir, false, &git.CloneOptions{
		URL:           registry.remoteRegistryConfig.Url,
		ReferenceName: branch,
		SingleBranch:  true,
	})
	require.NoError(t, err)
	require.NoError(t, ioutil.WriteFile(filepath.Join(dir, "other.txt"), []byte("x"), 0644))
	wt, err := repo.Worktree()
	require.NoError(t, err)
	_, err = wt.Add("other.txt")
	require.NoError(t, err)
	_, err = wt.Commit("competing registration", &git.CommitOptions{
		Author: &object.Signature{Name: "other", Email: "o@o", When: time.Now()},
	})
	require.NoError(t, err)
	require.NoError(t, repo.Push(&git.PushOptions{}))
}

// When two registrations run at the same time, the one that pushes second sees
// a branch that has moved on. It must retry from a fresh clone instead of
// failing and losing the package.
func Test_registerConcurrentPush(t *testing.T) {
	withRegistry(t, func(ctx context.Context, registry *registry) {
		// Advance the branch right after our first clone (only once), so the
		// first push is rejected and the registration has to retry.
		fired := false
		afterRegistryCloneHook = func() {
			if fired {
				return
			}
			fired = true
			advanceBranch(t, registry)
		}
		defer func() { afterRegistryCloneHook = nil }()

		err := registry.RegisterPackage(ctx, "github.com/toitware/toit-morse", "v1.0.6")
		assert.NoError(t, err)
		assert.True(t, fired, "the clone hook should have fired")

		checkPkgExists(t, registry, "github.com/toitware/toit-morse", "1.0.6")
	})
}
