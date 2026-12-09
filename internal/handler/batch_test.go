package handler

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/mgfan1/go-metrics/internal/idempotency"
	models "github.com/mgfan1/go-metrics/internal/model"
	"github.com/mgfan1/go-metrics/internal/realip"
	"github.com/mgfan1/go-metrics/internal/storage"
)

func TestUpdatesJSONStatuses(t *testing.T) {
	cases := []struct {
		name string
		body string
		want int
	}{
		{"валидный батч", `[{"id":"Alloc","type":"gauge","value":1.5},{"id":"PollCount","type":"counter","delta":2}]`, http.StatusOK},
		{"пустой батч", `[]`, http.StatusOK},
		{"битый JSON", `[{"id":`, http.StatusBadRequest},
		{"не массив", `{"id":"Alloc","type":"gauge","value":1}`, http.StatusBadRequest},
		{"нет имени", `[{"id":"","type":"gauge","value":1}]`, http.StatusNotFound},
		{"неизвестный тип", `[{"id":"Alloc","type":"summary","value":1}]`, http.StatusBadRequest},
		{"gauge без значения", `[{"id":"Alloc","type":"gauge"}]`, http.StatusBadRequest},
		{"counter без значения", `[{"id":"PollCount","type":"counter"}]`, http.StatusBadRequest},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			ts := newTestServer(t)
			defer ts.Close()

			resp, _ := postJSON(t, ts, "/updates/", c.body)
			defer resp.Body.Close()
			assert.Equal(t, c.want, resp.StatusCode)
			if c.want == http.StatusOK {
				assert.Contains(t, resp.Header.Get("Content-Type"), "application/json")
			}
		})
	}
}

func TestUpdatesJSONEmptyBatchReturnsEmptyList(t *testing.T) {
	ts := newTestServer(t)
	defer ts.Close()

	resp, body := postJSON(t, ts, "/updates/", `[]`)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	var batch []models.Metrics
	require.NoError(t, json.Unmarshal([]byte(body), &batch))
	assert.Empty(t, batch)
}

func TestUpdatesJSONWithDuplicates(t *testing.T) {
	ts := newTestServer(t)
	defer ts.Close()

	body := `[{"id":"PollCount","type":"counter","delta":5},
	          {"id":"Alloc","type":"gauge","value":1.5},
	          {"id":"PollCount","type":"counter","delta":3},
	          {"id":"Alloc","type":"gauge","value":42.1}]`

	resp, _ := postJSON(t, ts, "/updates/", body)
	defer resp.Body.Close()
	require.Equal(t, http.StatusOK, resp.StatusCode)

	resp, counter := postJSON(t, ts, "/value/", `{"id":"PollCount","type":"counter"}`)
	defer resp.Body.Close()

	var got models.Metrics
	require.NoError(t, json.Unmarshal([]byte(counter), &got))
	require.NotNil(t, got.Delta)
	assert.Equal(t, int64(8), *got.Delta, "дельты counter с одним ID должны сложиться")

	resp, gauge := postJSON(t, ts, "/value/", `{"id":"Alloc","type":"gauge"}`)
	defer resp.Body.Close()
	require.NoError(t, json.Unmarshal([]byte(gauge), &got))
	require.NotNil(t, got.Value)
	assert.Equal(t, 42.1, *got.Value, "у gauge с одним ID должно остаться последнее значение")
}

func TestUpdatesJSONRejectsBatchWholly(t *testing.T) {
	ts := newTestServer(t)
	defer ts.Close()

	body := `[{"id":"Alloc","type":"gauge","value":1.5},{"id":"Bad","type":"summary","value":1}]`

	resp, _ := postJSON(t, ts, "/updates/", body)
	defer resp.Body.Close()
	require.Equal(t, http.StatusBadRequest, resp.StatusCode)

	resp, _ = postJSON(t, ts, "/value/", `{"id":"Alloc","type":"gauge"}`)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusNotFound, resp.StatusCode, "битый батч не должен применяться частично")
}

func TestUpdatesJSONWithoutTrailingSlash(t *testing.T) {
	ts := newTestServer(t)
	defer ts.Close()

	resp, _ := postJSON(t, ts, "/updates", `[{"id":"Alloc","type":"gauge","value":1}]`)
	defer resp.Body.Close()
	assert.Equal(t, http.StatusOK, resp.StatusCode)
}

func postBatch(t *testing.T, ts *httptest.Server, key, body string) int {
	t.Helper()

	req, err := http.NewRequest(http.MethodPost, ts.URL+"/updates/", strings.NewReader(body))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set(idempotency.Header, key)

	resp, err := ts.Client().Do(req)
	require.NoError(t, err)
	defer resp.Body.Close()

	return resp.StatusCode
}

func TestUpdatesJSONSkipsAppliedKey(t *testing.T) {
	store := storage.NewMemStorage()
	spy := &auditSpy{}
	ts := httptest.NewServer(New(store, nil, spy, zap.NewNop()).Router(zap.NewNop(), "", nil, realip.Trust{}))
	defer ts.Close()

	const body = `[{"id":"PollCount","type":"counter","delta":3}]`
	for _, key := range []string{"batch-1", "batch-1", "batch-2"} {
		assert.Equal(t, http.StatusOK, postBatch(t, ts, key, body), "на повтор сервер отвечает так же, как на первый запрос")
	}

	got, err := store.Counter(t.Context(), "PollCount")
	require.NoError(t, err)
	assert.Equal(t, int64(6), got, "батч с уже применённым ключом не должен применяться второй раз")
	assert.Len(t, spy.got(), 2, "повтор не применялся, и аудиту о нём сообщать нечего")
}

func TestUpdatesJSONRejectsLongKey(t *testing.T) {
	store := storage.NewMemStorage()
	ts := httptest.NewServer(New(store, nil, nil, zap.NewNop()).Router(zap.NewNop(), "", nil, realip.Trust{}))
	defer ts.Close()

	code := postBatch(t, ts, strings.Repeat("k", idempotency.MaxLen+1), `[{"id":"PollCount","type":"counter","delta":3}]`)
	assert.Equal(t, http.StatusBadRequest, code)

	_, err := store.Counter(t.Context(), "PollCount")
	assert.ErrorIs(t, err, storage.ErrNotFound)
}
