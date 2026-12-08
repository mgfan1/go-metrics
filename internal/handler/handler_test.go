package handler

import (
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/mgfan1/go-metrics/internal/hash"
	"github.com/mgfan1/go-metrics/internal/realip"
	"github.com/mgfan1/go-metrics/internal/storage"
	"github.com/mgfan1/go-metrics/internal/storage/mocks"
)

func newTestServer(t *testing.T) *httptest.Server {
	t.Helper()
	h := New(storage.NewMemStorage(), nil, nil, zap.NewNop())
	return httptest.NewServer(h.Router(zap.NewNop(), "", nil, realip.Trust{}))
}

func do(t *testing.T, ts *httptest.Server, method, path string) (int, string) {
	t.Helper()
	req, err := http.NewRequest(method, ts.URL+path, nil)
	require.NoError(t, err)

	resp, err := ts.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	body, err := io.ReadAll(resp.Body)
	require.NoError(t, err)
	return resp.StatusCode, string(body)
}

func TestUpdateStatuses(t *testing.T) {
	ts := newTestServer(t)
	defer ts.Close()

	cases := []struct {
		name string
		path string
		want int
	}{
		{"валидный gauge", "/update/gauge/Alloc/13.5", http.StatusOK},
		{"валидный counter", "/update/counter/PollCount/5", http.StatusOK},
		{"отрицательный gauge", "/update/gauge/Temp/-7.25", http.StatusOK},
		{"неизвестный тип", "/update/unknown/x/1", http.StatusBadRequest},
		{"gauge не число", "/update/gauge/Alloc/foo", http.StatusBadRequest},
		{"gauge NaN", "/update/gauge/Alloc/NaN", http.StatusBadRequest},
		{"gauge бесконечность", "/update/gauge/Alloc/+Inf", http.StatusBadRequest},
		{"counter дробный", "/update/counter/PollCount/1.5", http.StatusBadRequest},
		{"нет значения", "/update/counter/PollCount", http.StatusNotFound},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			code, _ := do(t, ts, http.MethodPost, c.path)
			assert.Equal(t, c.want, code)
		})
	}
}

func TestUpdateThenRead(t *testing.T) {
	ts := newTestServer(t)
	defer ts.Close()

	post := func(path string) {
		code, _ := do(t, ts, http.MethodPost, path)
		require.Equal(t, http.StatusOK, code, path)
	}

	post("/update/gauge/Alloc/100.5")
	post("/update/gauge/Alloc/42.1")
	post("/update/counter/PollCount/5")
	post("/update/counter/PollCount/3")

	code, body := do(t, ts, http.MethodGet, "/value/gauge/Alloc")
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "42.1", body)

	code, body = do(t, ts, http.MethodGet, "/value/counter/PollCount")
	assert.Equal(t, http.StatusOK, code)
	assert.Equal(t, "8", body)

	code, _ = do(t, ts, http.MethodGet, "/value/gauge/Unknown")
	assert.Equal(t, http.StatusNotFound, code)
}

func TestStorageErrorGivesServerError(t *testing.T) {
	boom := errors.New("база упала")

	cases := []struct {
		name   string
		method string
		path   string
		expect func(*mocks.Repository)
	}{
		{"запись gauge", http.MethodPost, "/update/gauge/Alloc/1", func(s *mocks.Repository) {
			s.On("UpdateGauge", mock.Anything, "Alloc", 1.0).Return(boom)
		}},
		{"запись counter", http.MethodPost, "/update/counter/PollCount/1", func(s *mocks.Repository) {
			s.On("AddCounter", mock.Anything, "PollCount", int64(1)).Return(boom)
		}},
		{"чтение gauge", http.MethodGet, "/value/gauge/Alloc", func(s *mocks.Repository) {
			s.On("Gauge", mock.Anything, "Alloc").Return(0.0, boom)
		}},
		{"чтение counter", http.MethodGet, "/value/counter/PollCount", func(s *mocks.Repository) {
			s.On("Counter", mock.Anything, "PollCount").Return(int64(0), boom)
		}},
		{"список метрик", http.MethodGet, "/", func(s *mocks.Repository) {
			s.On("Snapshot", mock.Anything).Return(nil, nil, boom)
		}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			store := mocks.NewRepository(t)
			c.expect(store)

			ts := httptest.NewServer(New(store, nil, nil, zap.NewNop()).Router(zap.NewNop(), "", nil, realip.Trust{}))
			defer ts.Close()

			code, _ := do(t, ts, c.method, c.path)
			assert.Equal(t, http.StatusInternalServerError, code)
		})
	}
}

func TestBatchStorageErrorGivesServerError(t *testing.T) {
	store := mocks.NewRepository(t)
	store.On("UpdateBatch", mock.Anything, mock.Anything, mock.Anything).Return(false, errors.New("база упала"))

	ts := httptest.NewServer(New(store, nil, nil, zap.NewNop()).Router(zap.NewNop(), "", nil, realip.Trust{}))
	defer ts.Close()

	resp, _ := postJSON(t, ts, "/updates/", `[{"id":"Alloc","type":"gauge","value":1.5}]`)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusInternalServerError, resp.StatusCode)
}

func TestListPage(t *testing.T) {
	ts := newTestServer(t)
	defer ts.Close()

	do(t, ts, http.MethodPost, "/update/gauge/Alloc/1")
	do(t, ts, http.MethodPost, "/update/counter/PollCount/7")

	code, body := do(t, ts, http.MethodGet, "/")
	assert.Equal(t, http.StatusOK, code)
	assert.True(t, strings.Contains(body, "Alloc"), "на странице нет Alloc")
	assert.True(t, strings.Contains(body, "PollCount"), "на странице нет PollCount")
}

func TestTrustedSubnetGuardsOnlyUpdates(t *testing.T) {
	store := storage.NewMemStorage()
	require.NoError(t, store.UpdateGauge(t.Context(), "Alloc", 1.5))

	trust := realip.Trust{Subnet: netip.MustParsePrefix("10.0.0.0/8"), Proxy: netip.MustParsePrefix("127.0.0.0/8")}
	ts := httptest.NewServer(New(store, nil, nil, zap.NewNop()).Router(zap.NewNop(), "", nil, trust))
	defer ts.Close()

	cases := []struct {
		name   string
		method string
		path   string
		ip     string
		want   int
	}{
		{"обновление по URL без заголовка", http.MethodPost, "/update/gauge/Alloc/2", "", http.StatusForbidden},
		{"обновление по URL вне подсети", http.MethodPost, "/update/gauge/Alloc/2", "192.168.1.10", http.StatusForbidden},
		{"обновление по URL из подсети", http.MethodPost, "/update/gauge/Alloc/2", "10.1.2.3", http.StatusOK},
		{"обновление JSON вне подсети", http.MethodPost, "/update/", "192.168.1.10", http.StatusForbidden},
		{"батч вне подсети", http.MethodPost, "/updates/", "192.168.1.10", http.StatusForbidden},
		{"чтение значения без заголовка", http.MethodGet, "/value/gauge/Alloc", "", http.StatusOK},
		{"список метрик без заголовка", http.MethodGet, "/", "", http.StatusOK},
		{"проверка базы без заголовка", http.MethodGet, "/ping", "", http.StatusOK},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			req, err := http.NewRequest(c.method, ts.URL+c.path, nil)
			require.NoError(t, err)
			if c.ip != "" {
				req.Header.Set("X-Real-IP", c.ip)
			}

			resp, err := ts.Client().Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()

			assert.Equal(t, c.want, resp.StatusCode)
		})
	}
}

func TestTrustedSubnetIgnoresHeaderWithoutProxy(t *testing.T) {
	cases := []struct {
		name   string
		subnet string
		ip     string
		want   int
	}{
		{"чужой адрес в заголовке не пропускает", "10.0.0.0/8", "10.1.2.3", http.StatusForbidden},
		{"адрес соединения из подсети пропускает без заголовка", "127.0.0.0/8", "", http.StatusOK},
		{"адрес соединения из подсети пропускает с любым заголовком", "127.0.0.0/8", "192.168.1.10", http.StatusOK},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			trust := realip.Trust{Subnet: netip.MustParsePrefix(c.subnet)}
			ts := httptest.NewServer(New(storage.NewMemStorage(), nil, nil, zap.NewNop()).Router(zap.NewNop(), "", nil, trust))
			defer ts.Close()

			req, err := http.NewRequest(http.MethodPost, ts.URL+"/update/gauge/Alloc/2", nil)
			require.NoError(t, err)
			if c.ip != "" {
				req.Header.Set(realip.Header, c.ip)
			}

			resp, err := ts.Client().Do(req)
			require.NoError(t, err)
			defer resp.Body.Close()

			assert.Equal(t, c.want, resp.StatusCode)
		})
	}
}

func TestTrustedSubnetCheckedBeforeSignature(t *testing.T) {
	store := storage.NewMemStorage()
	trust := realip.Trust{Subnet: netip.MustParsePrefix("10.0.0.0/8")}
	ts := httptest.NewServer(New(store, nil, nil, zap.NewNop()).Router(zap.NewNop(), "ключ", nil, trust))
	defer ts.Close()

	body := `[{"id":"Alloc","type":"gauge","value":1}]`
	req, err := http.NewRequest(http.MethodPost, ts.URL+"/updates/", strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(hash.Header, hash.Sign([]byte(body), "чужой ключ"))

	resp, err := ts.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	assert.Equal(t, http.StatusForbidden, resp.StatusCode, "запрос вне подсети должен получить 403 раньше проверки подписи")
}
