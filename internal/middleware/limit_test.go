package middleware

import (
	"bytes"
	"compress/gzip"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/mgfan1/go-metrics/internal/crypt"
	"github.com/mgfan1/go-metrics/internal/hash"
)

// readAll дочитывает тело и отвечает его длиной, ошибку чтения разбирает BadBody, как в хендлерах.
func readAll(called *bool) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		*called = true

		got, err := io.ReadAll(r.Body)
		if err != nil {
			BadBody(w, err, "не прочитал тело запроса")
			return
		}
		_, _ = fmt.Fprint(w, len(got))
	})
}

func TestLimitBody(t *testing.T) {
	cases := []struct {
		name        string
		size        int
		knownLength bool
		want        int
		reached     bool
	}{
		{"длина из заголовка больше предела", MaxBodySize + 1, true, http.StatusRequestEntityTooLarge, false},
		{"тело без длины больше предела", MaxBodySize + 1, false, http.StatusRequestEntityTooLarge, true},
		{"тело без длины ровно в предел", MaxBodySize, false, http.StatusOK, true},
		{"обычный батч", len(body), true, http.StatusOK, true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/updates/", strings.NewReader(strings.Repeat("x", c.size)))
			if !c.knownLength {
				req.ContentLength = -1
			}

			called := false
			rec := httptest.NewRecorder()
			LimitBody(readAll(&called)).ServeHTTP(rec, req)

			assert.Equal(t, c.want, rec.Code)
			assert.Equal(t, c.reached, called, "хендлер вызван не тогда, когда ожидалось")
			if c.want == http.StatusOK {
				assert.Equal(t, strconv.Itoa(c.size), rec.Body.String(), "тело дошло до хендлера не целиком")
			}
		})
	}
}

func TestBadBody(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want int
	}{
		{"тело упёрлось в предел", &http.MaxBytesError{Limit: MaxBodySize}, http.StatusRequestEntityTooLarge},
		{"предел внутри обёрнутой ошибки", fmt.Errorf("чтение тела: %w", &http.MaxBytesError{Limit: MaxBodySize}), http.StatusRequestEntityTooLarge},
		{"другая ошибка", io.ErrUnexpectedEOF, http.StatusBadRequest},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			rec := httptest.NewRecorder()
			BadBody(rec, c.err, "некорректный JSON")

			assert.Equal(t, c.want, rec.Code)
			if c.want == http.StatusBadRequest {
				assert.Contains(t, rec.Body.String(), "некорректный JSON")
			}
		})
	}
}

// Длина запросов здесь неизвестна, поэтому LimitBody их пропускает, и предел срабатывает в обёртке, которая читает тело.
func TestBodyReadersAnswer413(t *testing.T) {
	big := strings.Repeat("x", MaxBodySize+1)

	var bomb bytes.Buffer
	zw := gzip.NewWriter(&bomb)
	_, err := zw.Write([]byte(big))
	require.NoError(t, err)
	require.NoError(t, zw.Close())
	require.Less(t, bomb.Len(), MaxBodySize, "сжатое тело само по себе должно проходить предел")

	cases := []struct {
		name    string
		wrap    func(http.Handler) http.Handler
		body    []byte
		headers map[string]string
		reached bool
	}{
		{"Decrypt", Decrypt(privateKey(t), zap.NewNop()), []byte(big), map[string]string{crypt.Header: "ключ"}, false},
		{"HashCheck", HashCheck("ключ", zap.NewNop()), []byte(big), map[string]string{hash.Header: "подпись"}, false},
		{"Gzip распаковывает больше предела", Gzip, bomb.Bytes(), map[string]string{"Content-Encoding": "gzip"}, true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req := httptest.NewRequest(http.MethodPost, "/updates/", bytes.NewReader(c.body))
			req.ContentLength = -1
			for name, value := range c.headers {
				req.Header.Set(name, value)
			}

			called := false
			rec := httptest.NewRecorder()
			LimitBody(c.wrap(readAll(&called))).ServeHTTP(rec, req)

			assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)
			assert.Equal(t, c.reached, called, "предел сработал не в той обёртке")
		})
	}
}
