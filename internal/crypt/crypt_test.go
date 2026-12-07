package crypt

import (
	"bytes"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/rsa"
	"crypto/sha256"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"math/big"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

var generateKeys = sync.OnceValues(func() ([]*rsa.PrivateKey, error) {
	var keys []*rsa.PrivateKey
	for range 2 {
		key, err := rsa.GenerateKey(rand.Reader, 2048)
		if err != nil {
			return nil, err
		}
		keys = append(keys, key)
	}
	return keys, nil
})

func testKeys(t *testing.T) (*rsa.PrivateKey, *rsa.PrivateKey) {
	t.Helper()

	keys, err := generateKeys()
	require.NoError(t, err)
	return keys[0], keys[1]
}

func writePEM(t *testing.T, blockType string, der []byte) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "key.pem")
	require.NoError(t, os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: blockType, Bytes: der}), 0o600))
	return path
}

func certificate(t *testing.T, key *rsa.PrivateKey) []byte {
	t.Helper()

	tmpl := &x509.Certificate{
		SerialNumber: big.NewInt(1),
		NotBefore:    time.Now(),
		NotAfter:     time.Now().Add(time.Hour),
	}
	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	require.NoError(t, err)
	return der
}

func TestEncryptDecrypt(t *testing.T) {
	priv, _ := testKeys(t)

	cases := []struct {
		name  string
		plain []byte
	}{
		{"батч метрик", []byte(`[{"id":"Alloc","type":"gauge","value":13.5}]`)},
		{"тело больше предела RSA", bytes.Repeat([]byte("метрика "), 8<<10)},
		{"пустое тело", nil},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			key, body, err := Encrypt(&priv.PublicKey, c.plain)
			require.NoError(t, err)
			assert.False(t, bytes.Equal(c.plain, body), "тело ушло открытым")

			got, err := Decrypt(priv, key, body)
			require.NoError(t, err)
			assert.True(t, bytes.Equal(c.plain, got), "расшифрованное тело не совпало с исходным")
		})
	}
}

func TestEncryptUsesNewKeyEachTime(t *testing.T) {
	priv, _ := testKeys(t)

	aesKey := func(sealedKey string) []byte {
		encrypted, err := base64.StdEncoding.DecodeString(sealedKey)
		require.NoError(t, err)
		key, err := rsa.DecryptOAEP(sha256.New(), nil, priv, encrypted, nil)
		require.NoError(t, err)
		return key
	}

	key1, _, err := Encrypt(&priv.PublicKey, []byte("одинаковое тело"))
	require.NoError(t, err)
	key2, _, err := Encrypt(&priv.PublicKey, []byte("одинаковое тело"))
	require.NoError(t, err)

	first, second := aesKey(key1), aesKey(key2)
	assert.Len(t, first, 32)
	assert.NotEqual(t, first, second, "ключ AES повторился")
}

func TestEncryptRejectsNilKey(t *testing.T) {
	_, _, err := Encrypt(nil, []byte("секретные метрики"))
	assert.Error(t, err)
}

func TestDecryptRejects(t *testing.T) {
	priv, other := testKeys(t)

	key, body, err := Encrypt(&priv.PublicKey, []byte("секретные метрики"))
	require.NoError(t, err)

	tampered := bytes.Clone(body)
	tampered[len(tampered)-1] ^= 0xff

	key128 := bytes.Repeat([]byte{7}, 16)
	sealed128, err := rsa.EncryptOAEP(sha256.New(), rand.Reader, &priv.PublicKey, key128, nil)
	require.NoError(t, err)
	aead128, err := newAEAD(key128)
	require.NoError(t, err)
	body128 := aead128.Seal(nil, nil, []byte("секретные метрики"), nil)

	cases := []struct {
		name string
		priv *rsa.PrivateKey
		key  string
		body []byte
	}{
		{"нет приватного ключа", nil, key, body},
		{"чужой приватный ключ", other, key, body},
		{"испорченное тело", priv, key, tampered},
		{"тело короче nonce", priv, key, body[:8]},
		{"ключ не в base64", priv, "не base64", body},
		{"ключ не от RSA-OAEP", priv, base64.StdEncoding.EncodeToString([]byte("мусор")), body},
		{"ключ AES-128 вместо AES-256", priv, base64.StdEncoding.EncodeToString(sealed128), body128},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := Decrypt(c.priv, c.key, c.body)
			assert.Error(t, err)
		})
	}
}

func TestLoadPublicKey(t *testing.T) {
	priv, _ := testKeys(t)

	pkix, err := x509.MarshalPKIXPublicKey(&priv.PublicKey)
	require.NoError(t, err)

	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	ecPKIX, err := x509.MarshalPKIXPublicKey(&ec.PublicKey)
	require.NoError(t, err)

	cases := []struct {
		name      string
		blockType string
		der       []byte
		wantErr   bool
	}{
		{"PKIX", "PUBLIC KEY", pkix, false},
		{"PKCS #1", "RSA PUBLIC KEY", x509.MarshalPKCS1PublicKey(&priv.PublicKey), false},
		{"сертификат", "CERTIFICATE", certificate(t, priv), false},
		{"ключ не RSA", "PUBLIC KEY", ecPKIX, true},
		{"приватный ключ вместо публичного", "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(priv), true},
		{"битый PKIX", "PUBLIC KEY", []byte("мусор"), true},
		{"битый сертификат", "CERTIFICATE", []byte("мусор"), true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := LoadPublicKey(writePEM(t, c.blockType, c.der))
			if c.wantErr {
				assert.Error(t, err)
				return
			}

			require.NoError(t, err)
			assert.True(t, priv.PublicKey.Equal(got))
		})
	}
}

func TestLoadPrivateKey(t *testing.T) {
	priv, _ := testKeys(t)

	pkcs8, err := x509.MarshalPKCS8PrivateKey(priv)
	require.NoError(t, err)

	ec, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	require.NoError(t, err)
	ecPKCS8, err := x509.MarshalPKCS8PrivateKey(ec)
	require.NoError(t, err)

	cases := []struct {
		name      string
		blockType string
		der       []byte
		wantErr   bool
	}{
		{"PKCS #1", "RSA PRIVATE KEY", x509.MarshalPKCS1PrivateKey(priv), false},
		{"PKCS #8", "PRIVATE KEY", pkcs8, false},
		{"ключ не RSA", "PRIVATE KEY", ecPKCS8, true},
		{"публичный ключ вместо приватного", "RSA PUBLIC KEY", x509.MarshalPKCS1PublicKey(&priv.PublicKey), true},
		{"битый PKCS #1", "RSA PRIVATE KEY", []byte("мусор"), true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := LoadPrivateKey(writePEM(t, c.blockType, c.der))
			if c.wantErr {
				assert.Error(t, err)
				return
			}

			require.NoError(t, err)
			assert.True(t, priv.Equal(got))
		})
	}
}

func TestLoadKeyFileErrors(t *testing.T) {
	notPEM := filepath.Join(t.TempDir(), "key.pem")
	require.NoError(t, os.WriteFile(notPEM, []byte("это не PEM"), 0o600))
	missing := filepath.Join(t.TempDir(), "нет.pem")

	for _, path := range []string{notPEM, missing} {
		_, err := LoadPublicKey(path)
		assert.Error(t, err)

		_, err = LoadPrivateKey(path)
		assert.Error(t, err)
	}
}
