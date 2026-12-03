package handler

import (
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/mgfan1/go-metrics/internal/hash"
	"github.com/mgfan1/go-metrics/internal/middleware"
	"github.com/mgfan1/go-metrics/internal/storage"
)

func TestRouterLimitsBody(t *testing.T) {
	metric := `{"id":"Alloc","type":"gauge","value":1}`
	batch := "[" + strings.Repeat(metric+",", middleware.MaxBodySize/len(metric)) + metric + "]"
	require.Greater(t, len(batch), middleware.MaxBodySize)

	cases := []struct {
		name string
		key  string
		gzip bool
	}{
		{name: "большое тело без сжатия"},
		{name: "сжатый батч больше предела после распаковки", gzip: true},
		{name: "сжатый подписанный батч больше предела после распаковки", key: key, gzip: true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			var reqBody io.Reader = strings.NewReader(batch)
			if c.gzip {
				reqBody = gzipBody(t, batch)
			}

			req := httptest.NewRequest(http.MethodPost, "/updates/", reqBody)
			req.Header.Set("Content-Type", "application/json")
			if c.gzip {
				req.Header.Set("Content-Encoding", "gzip")
			}
			if c.key != "" {
				req.Header.Set(hash.Header, hash.Sign([]byte(batch), c.key))
			}

			store := storage.NewMemStorage()
			rec := httptest.NewRecorder()
			New(store, nil, nil, zap.NewNop()).Router(zap.NewNop(), c.key, nil).ServeHTTP(rec, req)

			assert.Equal(t, http.StatusRequestEntityTooLarge, rec.Code)

			_, err := store.Gauge(t.Context(), "Alloc")
			assert.Error(t, err, "батч больше предела не должен сохраниться")
		})
	}
}
