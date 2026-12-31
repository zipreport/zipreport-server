// SPDX-License-Identifier: MIT

package main

import (
	"crypto/sha256"
	"encoding/hex"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestCorpusBuildIsDeterministic(t *testing.T) {
	o := &options{dir: ".."}
	cases, err := loadCases(o)
	require.NoError(t, err)
	a, b := t.TempDir(), t.TempDir()
	require.NoError(t, buildCorpus(o, cases, a))
	require.NoError(t, buildCorpus(o, cases, b))
	for _, c := range cases {
		first, err := os.ReadFile(filepath.Join(a, c.Name+".zpt"))
		require.NoError(t, err)
		second, err := os.ReadFile(filepath.Join(b, c.Name+".zpt"))
		require.NoError(t, err)
		assert.Equal(t, first, second, c.Name)
		assert.NotEmpty(t, c.Assert, c.Name)
		assert.Contains(t, []string{"ordinary", "paged"}, c.Group, c.Name)
	}
}

func TestVendoredPagedJS(t *testing.T) {
	data, err := os.ReadFile("../corpus/toc-pagedjs/paged.polyfill.js")
	require.NoError(t, err)
	sum := sha256.Sum256(data)
	assert.Equal(t, "f59f361802416c770d549a647958649af2cf6601999924bc00e4f507dad5269f", hex.EncodeToString(sum[:]))
}
