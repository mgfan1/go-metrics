package middleware

import (
	"bytes"
	"crypto/rsa"
	"io"
	"net/http"

	"go.uber.org/zap"

	"github.com/mgfan1/go-metrics/internal/crypt"
)

// Decrypt расшифровывает ключом priv тела запросов с заголовком crypt.Header и отклоняет кодом 400 те, что не расшифровались, nil priv расшифровку отключает. Тело читается в буфер целиком, его размер ограничивает LimitBody раньше в цепочке.
func Decrypt(priv *rsa.PrivateKey, log *zap.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if priv == nil {
			return next
		}

		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			sealedKey := r.Header.Get(crypt.Header)
			if sealedKey == "" {
				next.ServeHTTP(w, r)
				return
			}

			buf := buffers.Get()
			defer putBuffer(buf)

			if _, err := buf.ReadFrom(r.Body); err != nil {
				log.Warn("не прочитал тело запроса", zap.Error(err))
				BadBody(w, err, "не прочитал тело запроса")
				return
			}

			plain, err := crypt.Decrypt(priv, sealedKey, buf.Bytes())
			if err != nil {
				log.Warn("не расшифровал тело запроса", zap.String("uri", r.RequestURI), zap.Error(err))
				http.Error(w, "не удалось расшифровать тело запроса", http.StatusBadRequest)
				return
			}

			r.Body = io.NopCloser(bytes.NewReader(plain))
			r.ContentLength = int64(len(plain))

			next.ServeHTTP(w, r)
		})
	}
}
