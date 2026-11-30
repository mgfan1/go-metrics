package middleware

import (
	"bytes"
	"crypto/rand"
	"crypto/rsa"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"testing/iotest"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/mgfan1/go-metrics/internal/crypt"
)

var generateKey = sync.OnceValues(func() (*rsa.PrivateKey, error) {
	return rsa.GenerateKey(rand.Reader, 2048)
})

func privateKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()

	key, err := generateKey()
	require.NoError(t, err)
	return key
}

func serveDecrypt(priv *rsa.PrivateKey, req *http.Request) (*httptest.ResponseRecorder, bool) {
	called := false
	rec := httptest.NewRecorder()
	Decrypt(priv, zap.NewNop())(echo(&called)).ServeHTTP(rec, req)
	return rec, called
}

func encryptedRequest(t *testing.T, priv *rsa.PrivateKey, plain string) (*http.Request, []byte) {
	t.Helper()

	key, sealed, err := crypt.Encrypt(&priv.PublicKey, []byte(plain))
	require.NoError(t, err)

	req := httptest.NewRequest(http.MethodPost, "/updates/", bytes.NewReader(sealed))
	req.Header.Set(crypt.Header, key)
	return req, sealed
}

func TestDecryptPassesPlainBody(t *testing.T) {
	priv := privateKey(t)
	req, _ := encryptedRequest(t, priv, body)

	rec, called := serveDecrypt(priv, req)

	require.True(t, called)
	assert.Equal(t, http.StatusOK, rec.Code)
	assert.Equal(t, body, rec.Body.String())
}

func TestDecryptSkipsRequestWithoutKey(t *testing.T) {
	req := httptest.NewRequest(http.MethodPost, "/updates/", strings.NewReader(body))

	rec, called := serveDecrypt(privateKey(t), req)

	require.True(t, called, "запрос без заголовка ключа должен дойти до хендлера")
	assert.Equal(t, body, rec.Body.String())
}

func TestDecryptDisabledWithoutPrivateKey(t *testing.T) {
	req, sealed := encryptedRequest(t, privateKey(t), body)

	rec, called := serveDecrypt(nil, req)

	require.True(t, called)
	assert.Equal(t, string(sealed), rec.Body.String(), "без ключа тело не трогаем")
}

func TestDecryptRejectsBrokenRequest(t *testing.T) {
	priv := privateKey(t)

	cases := []struct {
		name   string
		mutate func(r *http.Request, sealed []byte) *http.Request
	}{
		{"ключ не в base64", func(r *http.Request, _ []byte) *http.Request {
			r.Header.Set(crypt.Header, "не base64")
			return r
		}},
		{"испорченное тело", func(r *http.Request, sealed []byte) *http.Request {
			broken := bytes.Clone(sealed)
			broken[len(broken)-1] ^= 0xff

			req := httptest.NewRequest(http.MethodPost, "/updates/", bytes.NewReader(broken))
			req.Header = r.Header
			return req
		}},
		{"тело не читается", func(r *http.Request, _ []byte) *http.Request {
			r.Body = io.NopCloser(iotest.ErrReader(errors.New("соединение оборвалось")))
			return r
		}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req, sealed := encryptedRequest(t, priv, body)

			rec, called := serveDecrypt(priv, c.mutate(req, sealed))

			assert.False(t, called, "нерасшифрованный запрос не должен дойти до хендлера")
			assert.Equal(t, http.StatusBadRequest, rec.Code)
		})
	}
}
