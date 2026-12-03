package main

import (
	"bytes"
	"io"
	"os"
	"path/filepath"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"github.com/mgfan1/go-metrics/internal/crypt"
)

func TestRunWritesKeyPair(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "keys")
	var out bytes.Buffer

	require.NoError(t, run([]string{"-out", dir}, &out))

	priv, err := crypt.LoadPrivateKey(filepath.Join(dir, "private.pem"))
	require.NoError(t, err)
	pub, err := crypt.LoadPublicKey(filepath.Join(dir, "public.pem"))
	require.NoError(t, err)

	assert.True(t, priv.PublicKey.Equal(pub), "ключи из разных пар")
	assert.Equal(t, 2048, priv.N.BitLen())
	assert.Contains(t, out.String(), filepath.Join(dir, "public.pem"))
}

func TestRunKeepsExistingKeys(t *testing.T) {
	cases := []struct {
		name     string
		existing string
		missing  string
	}{
		{"есть приватный ключ", "private.pem", "public.pem"},
		{"есть публичный ключ", "public.pem", "private.pem"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			dir := t.TempDir()
			existing := filepath.Join(dir, c.existing)
			require.NoError(t, os.WriteFile(existing, []byte("старый ключ"), 0o600))

			require.Error(t, run([]string{"-out", dir}, io.Discard))

			old, err := os.ReadFile(existing)
			require.NoError(t, err)
			assert.Equal(t, "старый ключ", string(old))

			_, err = os.Stat(filepath.Join(dir, c.missing))
			assert.ErrorIs(t, err, os.ErrNotExist, "при отказе не должно остаться половины пары")
		})
	}
}

func TestRunArgs(t *testing.T) {
	assert.NoError(t, run([]string{"-h"}, io.Discard), "справка не ошибка")
	assert.ErrorIs(t, run([]string{"-size", "2048"}, io.Discard), errUsage)
	assert.Error(t, run([]string{"-bits", "512", "-out", t.TempDir()}, io.Discard), "ключ короче 1024 бит Go не создаёт")
}
