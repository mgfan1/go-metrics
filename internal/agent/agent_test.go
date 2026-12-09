package agent

import (
	"bytes"
	"compress/gzip"
	"context"
	"crypto/rand"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"runtime"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	"github.com/mgfan1/go-metrics/internal/config"
	"github.com/mgfan1/go-metrics/internal/crypt"
	"github.com/mgfan1/go-metrics/internal/handler"
	"github.com/mgfan1/go-metrics/internal/hash"
	"github.com/mgfan1/go-metrics/internal/idempotency"
	models "github.com/mgfan1/go-metrics/internal/model"
	"github.com/mgfan1/go-metrics/internal/realip"
	"github.com/mgfan1/go-metrics/internal/retry"
	"github.com/mgfan1/go-metrics/internal/storage"
)

type captured struct {
	path    string
	headers http.Header
	raw     []byte
}

func newCollector() (*httptest.Server, func() []captured) {
	var mu sync.Mutex
	var got []captured

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)

		mu.Lock()
		got = append(got, captured{path: r.URL.Path, headers: r.Header.Clone(), raw: raw})
		mu.Unlock()

		w.WriteHeader(http.StatusOK)
	}))

	return srv, func() []captured {
		mu.Lock()
		defer mu.Unlock()
		return append([]captured(nil), got...)
	}
}

func newAgent(t testing.TB, serverURL, key string) *Agent {
	t.Helper()
	return newEncryptingAgent(t, serverURL, key, nil)
}

func newEncryptingAgent(t testing.TB, serverURL, key string, pub *rsa.PublicKey) *Agent {
	t.Helper()

	a, err := New(config.Agent{
		Addr:           strings.TrimPrefix(serverURL, "http://"),
		ReportInterval: time.Second,
		PollInterval:   time.Second,
		Key:            key,
		RateLimit:      1,
	}, pub, zap.NewNop())
	require.NoError(t, err)

	return a
}

func httpClientTransport(t *testing.T, a *Agent) *http.Transport {
	t.Helper()

	ht, ok := a.transport.(*httpTransport)
	require.True(t, ok, "агент отправляет не по HTTP")
	transport, ok := ht.client.Transport.(*http.Transport)
	require.True(t, ok)

	return transport
}

func report(t *testing.T, a *Agent) {
	t.Helper()
	a.deliver(t.Context(), a.snapshot(), a.log)
}

func gaugeReportJob() reportJob {
	value := 1.0
	return reportJob{batch: []models.Metrics{{ID: "Alloc", MType: models.Gauge, Value: &value}}}
}

func batchOf(n int) reportJob {
	delta := int64(5)

	batch := make([]models.Metrics, 0, n)
	batch = append(batch, models.Metrics{ID: "PollCount", MType: models.Counter, Delta: &delta})
	for i := 1; i < n; i++ {
		value := float64(i)
		batch = append(batch, models.Metrics{ID: "Gauge" + strconv.Itoa(i), MType: models.Gauge, Value: &value})
	}

	return reportJob{key: "batch-key", batch: batch}
}

func unpack(t *testing.T, raw []byte) []models.Metrics {
	t.Helper()

	zr, err := gzip.NewReader(bytes.NewReader(raw))
	require.NoError(t, err)

	body, err := io.ReadAll(zr)
	require.NoError(t, err, "gzip-поток оборван")
	require.NoError(t, zr.Close())

	var batch []models.Metrics
	require.NoError(t, json.Unmarshal(body, &batch))
	return batch
}

func TestPoll(t *testing.T) {
	a := newAgent(t, "localhost:8080", "")
	a.poll()
	a.poll()

	if a.pollCount.Load() != 2 {
		t.Errorf("pollCount = %d, хотел 2", a.pollCount.Load())
	}
	if _, ok := a.gauges["Alloc"]; !ok {
		t.Error("после poll нет метрики Alloc")
	}
	if len(a.gauges) != 28 {
		t.Errorf("собрал %d gauge, хотел 28", len(a.gauges))
	}
}

func TestPollSystem(t *testing.T) {
	a := newAgent(t, "localhost:8080", "")
	a.pollSystem()

	a.mu.RLock()
	defer a.mu.RUnlock()

	require.Contains(t, a.gauges, "TotalMemory")
	assert.Positive(t, a.gauges["TotalMemory"])
	assert.Contains(t, a.gauges, "FreeMemory")
	assert.Contains(t, a.gauges, "CPUutilization1", "нет утилизации первого ядра")

	cores, err := cpu.Counts(true)
	require.NoError(t, err)
	assert.Contains(t, a.gauges, "CPUutilization"+strconv.Itoa(cores), "метрики не по числу ядер")
}

func TestSnapshotIncludesSystemGauges(t *testing.T) {
	a := newAgent(t, "localhost:8080", "")
	a.poll()
	a.pollSystem()

	names := make(map[string]models.Metrics)
	for _, m := range a.snapshot().batch {
		names[m.ID] = m
	}

	for _, name := range []string{"TotalMemory", "FreeMemory", "CPUutilization1"} {
		m, ok := names[name]
		require.True(t, ok, "метрика %s не попала в батч", name)
		assert.Equal(t, models.Gauge, m.MType)
		assert.NotNil(t, m.Value)
	}
}

func pollCountOf(t *testing.T, j reportJob) int64 {
	t.Helper()

	require.NotEmpty(t, j.batch)
	require.Equal(t, "PollCount", j.batch[0].ID)
	require.NotNil(t, j.batch[0].Delta)

	return *j.batch[0].Delta
}

func TestSnapshotTakesPollCountOnce(t *testing.T) {
	a := newAgent(t, "localhost:8080", "")
	a.poll()
	a.poll()

	first := a.snapshot()
	assert.Equal(t, int64(2), pollCountOf(t, first))
	a.confirm(first.key)

	assert.Equal(t, int64(0), pollCountOf(t, a.snapshot()), "один и тот же PollCount ушёл дважды")
}

func TestSnapshotRepeatsUnconfirmedPollCount(t *testing.T) {
	a := newAgent(t, "localhost:8080", "")
	a.poll()
	a.poll()

	first := a.snapshot()
	require.NotEmpty(t, first.key)

	a.poll()
	again := a.snapshot()
	assert.Equal(t, first.key, again.key, "неподтверждённый PollCount должен уйти с прежним ключом")
	assert.Equal(t, int64(2), pollCountOf(t, again))

	a.confirm("other-batch")
	assert.Equal(t, first.key, a.snapshot().key, "чужой ключ не подтверждает PollCount")

	a.confirm(first.key)
	next := a.snapshot()
	assert.NotEqual(t, first.key, next.key)
	assert.Equal(t, int64(1), pollCountOf(t, next), "после подтверждения снимок берёт опросы, накопленные за это время")
}

func TestReport(t *testing.T) {
	srv, dump := newCollector()
	defer srv.Close()

	a := newAgent(t, srv.URL, "")
	a.poll()
	report(t, a)

	got := dump()
	require.Len(t, got, 1, "метрики должны уходить одним запросом")
	assert.Equal(t, "/updates/", got[0].path)

	batch := unpack(t, got[0].raw)
	require.Len(t, batch, 29)

	names := make(map[string]models.Metrics, len(batch))
	for _, m := range batch {
		names[m.ID] = m
	}

	alloc, ok := names["Alloc"]
	require.True(t, ok, "не отправлен gauge Alloc")
	assert.Equal(t, models.Gauge, alloc.MType)
	assert.NotNil(t, alloc.Value)
	assert.Nil(t, alloc.Delta)

	poll, ok := names["PollCount"]
	require.True(t, ok, "не отправлен counter PollCount")
	assert.Equal(t, models.Counter, poll.MType)
	require.NotNil(t, poll.Delta)
	assert.Equal(t, int64(1), *poll.Delta)
	assert.Nil(t, poll.Value)
}

func TestReportSendsGzip(t *testing.T) {
	srv, dump := newCollector()
	defer srv.Close()

	a := newAgent(t, srv.URL, "")
	a.poll()
	report(t, a)

	got := dump()
	require.Len(t, got, 1)

	c := got[0]
	assert.Equal(t, "application/json", c.headers.Get("Content-Type"))
	assert.Equal(t, "gzip", c.headers.Get("Content-Encoding"))

	require.GreaterOrEqual(t, len(c.raw), 2)
	assert.Equal(t, []byte{0x1f, 0x8b}, c.raw[:2], "тело не сжато gzip")

	for _, m := range unpack(t, c.raw) {
		assert.NotEmpty(t, m.ID)
	}
}

func TestReportSignsBody(t *testing.T) {
	srv, dump := newCollector()
	defer srv.Close()

	a := newAgent(t, srv.URL, "секрет")
	a.poll()
	report(t, a)

	got := dump()
	require.Len(t, got, 1)

	signature := got[0].headers.Get(hash.Header)
	require.NotEmpty(t, signature, "агент не подписал запрос")

	zr, err := gzip.NewReader(bytes.NewReader(got[0].raw))
	require.NoError(t, err)
	body, err := io.ReadAll(zr)
	require.NoError(t, err)

	assert.True(t, hash.Valid(body, "секрет", signature), "подпись не сходится с несжатым телом")
}

func TestReportWithoutKeyDoesNotSign(t *testing.T) {
	srv, dump := newCollector()
	defer srv.Close()

	a := newAgent(t, srv.URL, "")
	a.poll()
	report(t, a)

	got := dump()
	require.Len(t, got, 1)
	assert.Empty(t, got[0].headers.Get(hash.Header))
}

func TestAgentSendsSignedToRealServer(t *testing.T) {
	store := storage.NewMemStorage()
	srv := httptest.NewServer(handler.New(store, nil, nil, zap.NewNop()).Router(zap.NewNop(), "секрет", nil, realip.Trust{}))
	defer srv.Close()

	delta := int64(3)
	a := newAgent(t, srv.URL, "секрет")
	require.NoError(t, a.transport.send(t.Context(), "", []models.Metrics{{ID: "PollCount", MType: models.Counter, Delta: &delta}}))

	total, err := store.Counter(t.Context(), "PollCount")
	require.NoError(t, err, "сервер отверг подписанный запрос")
	assert.Equal(t, int64(3), total)
}

var generateKey = sync.OnceValues(func() (*rsa.PrivateKey, error) {
	return rsa.GenerateKey(rand.Reader, 2048)
})

func privateKey(t *testing.T) *rsa.PrivateKey {
	t.Helper()

	key, err := generateKey()
	require.NoError(t, err)
	return key
}

func TestReportEncryptsBody(t *testing.T) {
	srv, dump := newCollector()
	defer srv.Close()

	priv := privateKey(t)
	a := newEncryptingAgent(t, srv.URL, "", &priv.PublicKey)
	a.poll()
	report(t, a)

	got := dump()
	require.Len(t, got, 1)

	sealedKey := got[0].headers.Get(crypt.Header)
	require.NotEmpty(t, sealedKey, "агент не передал зашифрованный ключ")

	_, err := gzip.NewReader(bytes.NewReader(got[0].raw))
	assert.Error(t, err, "тело ушло открытым")

	plain, err := crypt.Decrypt(priv, sealedKey, got[0].raw)
	require.NoError(t, err)
	assert.NotEmpty(t, unpack(t, plain))
}

func TestAgentSendsEncryptedToRealServer(t *testing.T) {
	priv := privateKey(t)
	store := storage.NewMemStorage()
	srv := httptest.NewServer(handler.New(store, nil, nil, zap.NewNop()).Router(zap.NewNop(), "секрет", priv, realip.Trust{}))
	defer srv.Close()

	delta := int64(5)
	a := newEncryptingAgent(t, srv.URL, "секрет", &priv.PublicKey)
	require.NoError(t, a.transport.send(t.Context(), "", []models.Metrics{{ID: "PollCount", MType: models.Counter, Delta: &delta}}))

	total, err := store.Counter(t.Context(), "PollCount")
	require.NoError(t, err, "сервер не принял зашифрованный и подписанный запрос")
	assert.Equal(t, int64(5), total)
}

func TestSendMetricPayload(t *testing.T) {
	value := 42.5
	delta := int64(7)

	cases := []struct {
		name    string
		metric  models.Metrics
		present string
		absent  string
	}{
		{"gauge", models.Metrics{ID: "Alloc", MType: models.Gauge, Value: &value}, "value", "delta"},
		{"counter", models.Metrics{ID: "PollCount", MType: models.Counter, Delta: &delta}, "delta", "value"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			srv, dump := newCollector()
			defer srv.Close()

			a := newAgent(t, srv.URL, "")
			require.NoError(t, a.transport.send(t.Context(), "", []models.Metrics{c.metric}))

			got := dump()
			require.Len(t, got, 1)

			zr, err := gzip.NewReader(bytes.NewReader(got[0].raw))
			require.NoError(t, err)
			body, err := io.ReadAll(zr)
			require.NoError(t, err)

			var fields []map[string]any
			require.NoError(t, json.Unmarshal(body, &fields))
			require.Len(t, fields, 1)

			assert.Contains(t, fields[0], c.present)
			assert.NotContains(t, fields[0], c.absent)
		})
	}
}

func TestReportResetsPollCount(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	a := newAgent(t, srv.URL, "")
	a.poll()
	a.poll()
	report(t, a)

	if a.pollCount.Load() != 0 {
		t.Errorf("после report pollCount = %d, хотел 0", a.pollCount.Load())
	}
	key, _ := a.unconfirmed()
	assert.Empty(t, key, "сервер ответил успехом, и PollCount подтверждён")
}

func TestReportKeepsPollCountOnFailure(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	a := newAgent(t, srv.URL, "")
	a.poll()
	a.poll()
	report(t, a)

	key, delta := a.unconfirmed()
	require.NotEmpty(t, key)
	assert.Equal(t, int64(2), delta, "при ошибке отправки счётчик опросов терять нельзя")

	again := a.snapshot()
	assert.Equal(t, key, again.key, "следующий снимок должен повторить PollCount с тем же ключом")
	assert.Equal(t, int64(2), pollCountOf(t, again))
}

func TestReportSendsKeyOnlyWithPollCount(t *testing.T) {
	srv, dump := newCollector()
	defer srv.Close()

	a := newAgent(t, srv.URL, "")
	a.poll()
	j := a.snapshot()
	parts := split(j, 2)
	require.Len(t, parts, 2)

	for _, p := range parts {
		a.deliver(t.Context(), p, a.log)
	}

	got := dump()
	require.Len(t, got, 2)
	for _, c := range got {
		batch := unpack(t, c.raw)
		if batch[0].ID == "PollCount" {
			assert.Equal(t, j.key, c.headers.Get(idempotency.Header))
			continue
		}
		assert.Empty(t, c.headers.Get(idempotency.Header), "батчу только с gauge ключ не нужен")
	}
}

func TestRetryAfterTimeoutDoesNotDoubleCount(t *testing.T) {
	store := storage.NewMemStorage()
	router := handler.New(store, nil, nil, zap.NewNop()).Router(zap.NewNop(), "", nil, realip.Trust{})

	var requests atomic.Int32
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		router.ServeHTTP(w, r)
		if requests.Add(1) == 1 {
			time.Sleep(300 * time.Millisecond)
		}
	}))
	defer srv.Close()

	a := newAgent(t, srv.URL, "")
	a.transport.(*httpTransport).client.Timeout = 100 * time.Millisecond
	a.retrier = retry.New(zap.NewNop(), time.Millisecond, time.Millisecond)
	a.poll()
	a.poll()
	report(t, a)

	assert.GreaterOrEqual(t, requests.Load(), int32(2), "после таймаута агент должен был повторить батч")

	got, err := store.Counter(t.Context(), "PollCount")
	require.NoError(t, err)
	assert.Equal(t, int64(2), got, "повтор с тем же ключом сервер не должен применять второй раз")

	key, _ := a.unconfirmed()
	assert.Empty(t, key, "на повтор сервер ответил успехом, и PollCount подтверждён")
}

func TestRetriableSend(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"сервер недоступен", &url.Error{Op: "Post", URL: "http://localhost:8080/updates/", Err: &net.OpError{Op: "dial", Err: errors.New("соединение отклонено")}}, true},
		{"сервер ответил ошибкой", errors.New("сервер ответил 500 Internal Server Error"), false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, (&httpTransport{}).retriable(c.err))
		})
	}
}

func TestSendReturnsErrorOnBadStatus(t *testing.T) {
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.WriteHeader(http.StatusInternalServerError)
	}))
	defer srv.Close()

	value := 1.0
	a := newAgent(t, srv.URL, "")

	err := a.transport.send(t.Context(), "", []models.Metrics{{ID: "Alloc", MType: models.Gauge, Value: &value}})
	require.Error(t, err)
	assert.Contains(t, err.Error(), "500")
}

func TestAgentSendsToRealServer(t *testing.T) {
	store := storage.NewMemStorage()
	srv := httptest.NewServer(handler.New(store, nil, nil, zap.NewNop()).Router(zap.NewNop(), "", nil, realip.Trust{}))
	defer srv.Close()

	a := newAgent(t, srv.URL, "")
	a.poll()
	report(t, a)

	ctx := t.Context()

	v, err := store.Gauge(ctx, "Alloc")
	require.NoError(t, err, "сервер не сохранил Alloc")
	assert.Positive(t, v)

	d, err := store.Counter(ctx, "PollCount")
	require.NoError(t, err, "сервер не сохранил PollCount")
	assert.Equal(t, int64(1), d)
}

func TestSendSetsRealIP(t *testing.T) {
	srv, requests := newCollector()
	defer srv.Close()

	value := 1.5
	a := newAgent(t, srv.URL, "")
	require.NoError(t, a.transport.send(t.Context(), "", []models.Metrics{{ID: "Alloc", MType: models.Gauge, Value: &value}}))

	got := requests()
	require.Len(t, got, 1)
	assert.Equal(t, "127.0.0.1", got[0].headers.Get(realip.Header))
}

func TestAgentAndTrustedSubnet(t *testing.T) {
	cases := []struct {
		name    string
		subnet  netip.Prefix
		allowed bool
	}{
		{"агент в доверенной подсети", netip.MustParsePrefix("127.0.0.0/8"), true},
		{"агент вне доверенной подсети", netip.MustParsePrefix("10.0.0.0/8"), false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			store := storage.NewMemStorage()
			srv := httptest.NewServer(handler.New(store, nil, nil, zap.NewNop()).Router(zap.NewNop(), "", nil, realip.Trust{Subnet: c.subnet}))
			defer srv.Close()

			value := 2.5
			err := newAgent(t, srv.URL, "").transport.send(t.Context(), "", []models.Metrics{{ID: "Alloc", MType: models.Gauge, Value: &value}})

			_, readErr := store.Gauge(t.Context(), "Alloc")
			if c.allowed {
				require.NoError(t, err)
				assert.NoError(t, readErr)
				return
			}
			assert.ErrorContains(t, err, "403")
			assert.ErrorIs(t, readErr, storage.ErrNotFound)
		})
	}
}

func TestSendRealIPMatchesConnection(t *testing.T) {
	requireDualStackLocalhost(t)

	cases := []struct {
		name    string
		network string
		listen  string
		want    netip.Addr
	}{
		{"сервер только на IPv6", "tcp6", "[::1]:0", netip.IPv6Loopback()},
		{"сервер только на IPv4", "tcp4", "127.0.0.1:0", netip.MustParseAddr("127.0.0.1")},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lis, err := net.Listen(c.network, c.listen)
			if err != nil {
				t.Skipf("не слушается %s: %v", c.listen, err)
			}

			loopback := netip.PrefixFrom(c.want, c.want.BitLen())
			store := storage.NewMemStorage()
			router := handler.New(store, nil, nil, zap.NewNop()).Router(zap.NewNop(), "", nil, realip.Trust{Subnet: loopback, Proxy: loopback})

			var mu sync.Mutex
			var header, remote string
			srv := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				header, remote = r.Header.Get(realip.Header), r.RemoteAddr
				mu.Unlock()
				router.ServeHTTP(w, r)
			}))
			require.NoError(t, srv.Listener.Close())
			srv.Listener = lis
			srv.Start()
			defer srv.Close()

			_, port, err := net.SplitHostPort(lis.Addr().String())
			require.NoError(t, err)

			value := 1.5
			a := newAgent(t, net.JoinHostPort("localhost", port), "")
			require.NoError(t, a.transport.send(t.Context(), "", []models.Metrics{{ID: "Alloc", MType: models.Gauge, Value: &value}}))

			_, err = store.Gauge(t.Context(), "Alloc")
			require.NoError(t, err, "сервер должен был принять метрику")

			mu.Lock()
			defer mu.Unlock()
			peer, err := netip.ParseAddrPort(remote)
			require.NoError(t, err)
			assert.Equal(t, c.want, peer.Addr())
			assert.Equal(t, c.want.String(), header)
		})
	}
}

func requireDualStackLocalhost(t *testing.T) {
	t.Helper()

	addrs, err := net.DefaultResolver.LookupNetIP(t.Context(), "ip", "localhost")
	if err != nil {
		t.Skipf("localhost не разрешается: %v", err)
	}

	var v4, v6 bool
	for _, a := range addrs {
		if a.Unmap().Is4() {
			v4 = true
		} else {
			v6 = true
		}
	}
	if !v4 || !v6 {
		t.Skipf("localhost разрешается в %v, а нужны адреса обоих семейств", addrs)
	}
}

func TestWorkersRespectRateLimit(t *testing.T) {
	const limit = 3

	var mu sync.Mutex
	var active, peak int

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		mu.Lock()
		active++
		if active > peak {
			peak = active
		}
		mu.Unlock()

		time.Sleep(50 * time.Millisecond)

		mu.Lock()
		active--
		mu.Unlock()

		w.WriteHeader(http.StatusOK)
	}))
	defer srv.Close()

	a, err := New(config.Agent{
		Addr:           strings.TrimPrefix(srv.URL, "http://"),
		ReportInterval: time.Second,
		PollInterval:   time.Second,
		RateLimit:      limit,
	}, nil, zap.NewNop())
	require.NoError(t, err)

	httpClientTransport(t, a).MaxConnsPerHost = 0

	jobs := make(chan reportJob, 9)
	for range cap(jobs) {
		jobs <- gaugeReportJob()
	}
	close(jobs)

	a.runWorkers(t.Context(), jobs)

	mu.Lock()
	defer mu.Unlock()

	assert.LessOrEqual(t, peak, limit, "запросов в полёте больше лимита")
	assert.Greater(t, peak, 1, "воркеры отправляли по очереди")
}

func TestNewLimitsConnectionsPerHost(t *testing.T) {
	a, err := New(config.Agent{Addr: "localhost:8080", ReportInterval: 10 * time.Second, PollInterval: 2 * time.Second, RateLimit: 5}, nil, zap.NewNop())
	require.NoError(t, err)

	assert.Equal(t, 5, httpClientTransport(t, a).MaxConnsPerHost, "лимит запросов не дошёл до транспорта")
}

func TestNewFallsBackToSingleWorker(t *testing.T) {
	a, err := New(config.Agent{Addr: "localhost:8080", ReportInterval: 10 * time.Second, PollInterval: 2 * time.Second}, nil, zap.NewNop())
	require.NoError(t, err)
	assert.Equal(t, 1, a.rateLimit)
}

func TestSplitFeedsEveryWorker(t *testing.T) {
	src := batchOf(51)
	parts := split(src, 4)

	require.Len(t, parts, 4, "батч не разошёлся по воркерам")

	var total, counters, keys int

	for _, p := range parts {
		total += len(p.batch)
		if p.key != "" {
			keys++
		}

		for _, m := range p.batch {
			if m.MType == models.Counter {
				counters++
				assert.Equal(t, src.key, p.key, "ключ не у той части, что несёт PollCount")
			}
		}
	}

	assert.Equal(t, len(src.batch), total, "метрики потерялись при нарезке")
	assert.Equal(t, 1, counters, "PollCount попал больше чем в одну часть")
	assert.Equal(t, 1, keys, "ключ нужен только части с PollCount")
}

func TestSnapshotStartsWithPollCount(t *testing.T) {
	a := newAgent(t, "localhost:8080", "")
	a.poll()
	a.pollSystem()

	batch := a.snapshot().batch
	require.NotEmpty(t, batch)

	first := batch[0]
	assert.Equal(t, "PollCount", first.ID, "split отдаёт ключ первой части, PollCount обязан идти первым")
	assert.Equal(t, models.Counter, first.MType)
}

func TestSplitKeepsOneJobForOneWorker(t *testing.T) {
	src := batchOf(51)
	parts := split(src, 1)

	require.Len(t, parts, 1)
	assert.Len(t, parts[0].batch, len(src.batch))
	assert.Equal(t, src.key, parts[0].key)
}

func TestSplitDoesNotCutBatchTooFine(t *testing.T) {
	parts := split(batchOf(15), 8)

	require.Len(t, parts, 2, "мелкий батч раздробили по числу воркеров")
	for _, p := range parts {
		assert.GreaterOrEqual(t, len(p.batch), 7)
	}
}

func TestReportLoopSplitsBatchIntoJobs(t *testing.T) {
	a := newAgent(t, "localhost:8080", "")
	a.rateLimit = 4
	a.reportInterval = 10 * time.Millisecond
	a.poll()

	jobs := make(chan reportJob, 2*a.rateLimit)

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		a.reportLoop(ctx, jobs)
	}()

	var sent, total, counters int
	for total < 29 {
		select {
		case j := <-jobs:
			sent++
			total += len(j.batch)
			for _, m := range j.batch {
				if m.MType == models.Counter {
					counters++
				}
			}
		case <-time.After(time.Second):
			t.Fatal("reportLoop не отправил весь батч")
		}
	}

	cancel()
	<-done

	assert.Greater(t, sent, 1, "тик уехал одним заданием, воркеры простаивают")
	assert.Equal(t, 29, total)
	assert.Equal(t, 1, counters)
}

func TestReportLoopWaitsForQueueAndKeepsPollCount(t *testing.T) {
	a := newAgent(t, "localhost:8080", "")
	a.reportInterval = 10 * time.Millisecond
	a.poll()

	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()

	done := make(chan struct{})
	go func() {
		defer close(done)
		a.reportLoop(ctx, make(chan reportJob))
	}()

	require.Eventually(t, func() bool { return a.pollCount.Load() == 0 }, time.Second, time.Millisecond, "reportLoop не снял снапшот")

	select {
	case <-done:
		t.Fatal("reportLoop не стал ждать места в очереди")
	default:
	}

	cancel()

	select {
	case <-done:
	case <-time.After(time.Second):
		t.Fatal("reportLoop не вышел по отмене контекста")
	}

	key, delta := a.unconfirmed()
	assert.NotEmpty(t, key)
	assert.Equal(t, int64(1), delta, "PollCount не дождавшейся очереди части должен остаться неподтверждённым")
	assert.Equal(t, key, a.snapshot().key, "последний снимок повторит его с прежним ключом")
}

func TestRunStopsOnCancel(t *testing.T) {
	a := newAgent(t, "127.0.0.1:1", "")
	a.pollInterval = 10 * time.Millisecond
	a.reportInterval = 10 * time.Millisecond
	a.shutdownTimeout = 50 * time.Millisecond

	before := runtime.NumGoroutine()

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.Run(ctx)
	}()

	require.Eventually(t, func() bool { return a.pollCount.Load() > 2 }, time.Second, 10*time.Millisecond, "агент не собирает метрики")
	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("агент не остановился по отмене контекста")
	}

	time.Sleep(100 * time.Millisecond)
	assert.LessOrEqual(t, runtime.NumGoroutine(), before, "остались висящие горутины")
}

func TestRunDeliversInFlightBatchOnStop(t *testing.T) {
	cases := []struct {
		name   string
		reject bool
	}{
		{"сервер принял батч", false},
		{"сервер отклонил батч", true},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			store := storage.NewMemStorage()
			router := handler.New(store, nil, nil, zap.NewNop()).Router(zap.NewNop(), "", nil, realip.Trust{})

			var requests atomic.Int32
			release := make(chan struct{})
			var once sync.Once
			releaseAll := func() { once.Do(func() { close(release) }) }

			srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				first := requests.Add(1) == 1
				<-release
				if first && c.reject {
					w.WriteHeader(http.StatusInternalServerError)
					return
				}
				router.ServeHTTP(w, r)
			}))
			defer srv.Close()
			defer releaseAll()

			a := newAgent(t, srv.URL, "")
			a.pollInterval = 10 * time.Millisecond
			a.reportInterval = 20 * time.Millisecond

			ctx, cancel := context.WithCancel(t.Context())
			done := make(chan struct{})
			go func() {
				defer close(done)
				a.Run(ctx)
			}()

			require.Eventually(t, func() bool { return requests.Load() > 0 }, time.Second, time.Millisecond, "агент ничего не отправил")
			cancel()

			select {
			case <-done:
				t.Fatal("агент остановился, не дождавшись ответа сервера")
			case <-time.After(100 * time.Millisecond):
			}

			releaseAll()

			select {
			case <-done:
			case <-time.After(2 * time.Second):
				t.Fatal("агент не остановился после ответа сервера")
			}

			assert.Zero(t, a.pollCount.Load(), "часть опросов не дошла до сервера")
			key, _ := a.unconfirmed()
			assert.Empty(t, key, "отклонённый PollCount должен был уйти в последнем снимке")

			total, err := store.Counter(t.Context(), "PollCount")
			require.NoError(t, err)
			assert.Positive(t, total)
		})
	}
}

func TestLastJobsRepeatUnconfirmedAndSendRest(t *testing.T) {
	a := newAgent(t, "localhost:8080", "")
	a.poll()
	unconfirmed := a.snapshot()
	a.poll()
	a.poll()

	jobs := a.lastJobs()
	require.Len(t, jobs, 2)

	assert.Equal(t, unconfirmed.key, jobs[0].key, "неподтверждённый PollCount уходит с прежним ключом")
	assert.Equal(t, int64(1), pollCountOf(t, jobs[0]))

	rest := jobs[1]
	require.Len(t, rest.batch, 1)
	assert.NotEmpty(t, rest.key)
	assert.NotEqual(t, unconfirmed.key, rest.key)
	assert.Equal(t, int64(2), pollCountOf(t, rest), "опросы после неподтверждённого PollCount не должны потеряться")
	assert.Zero(t, a.pollCount.Load())
}

func TestRunSendsLastSnapshotOnStop(t *testing.T) {
	store := storage.NewMemStorage()
	srv := httptest.NewServer(handler.New(store, nil, nil, zap.NewNop()).Router(zap.NewNop(), "", nil, realip.Trust{}))
	defer srv.Close()

	a := newAgent(t, srv.URL, "")
	a.pollInterval = 5 * time.Millisecond
	a.reportInterval = time.Hour

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.Run(ctx)
	}()

	require.Eventually(t, func() bool { return a.pollCount.Load() >= 3 }, time.Second, time.Millisecond, "агент не собирает метрики")
	cancel()

	select {
	case <-done:
	case <-time.After(2 * time.Second):
		t.Fatal("агент не остановился по отмене контекста")
	}

	total, err := store.Counter(t.Context(), "PollCount")
	require.NoError(t, err, "последний снимок не дошёл до сервера")
	assert.GreaterOrEqual(t, total, int64(3))
	assert.Zero(t, a.pollCount.Load())

	_, err = store.Gauge(t.Context(), "Alloc")
	assert.NoError(t, err)
}

func gaugeIn(raw []byte, name string) (float64, bool) {
	zr, err := gzip.NewReader(bytes.NewReader(raw))
	if err != nil {
		return 0, false
	}

	var batch []models.Metrics
	if err := json.NewDecoder(zr).Decode(&batch); err != nil {
		return 0, false
	}

	for _, m := range batch {
		if m.ID == name && m.Value != nil {
			return *m.Value, true
		}
	}
	return 0, false
}

func TestRunLastSnapshotWinsOverSlowBatch(t *testing.T) {
	store := storage.NewMemStorage()
	router := handler.New(store, nil, nil, zap.NewNop()).Router(zap.NewNop(), "", nil, realip.Trust{})

	var holding atomic.Bool
	slowArrived := make(chan struct{})
	freshStored := make(chan struct{})
	var freshOnce sync.Once

	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, _ := io.ReadAll(r.Body)
		r.Body = io.NopCloser(bytes.NewReader(raw))
		marker, ok := gaugeIn(raw, "Marker")

		if ok && marker == 1 && holding.CompareAndSwap(false, true) {
			close(slowArrived)
			select {
			case <-freshStored:
			case <-time.After(300 * time.Millisecond):
			}
		}

		router.ServeHTTP(w, r)

		if ok && marker == 2 {
			freshOnce.Do(func() { close(freshStored) })
		}
	}))
	defer srv.Close()

	a, err := New(config.Agent{
		Addr:           strings.TrimPrefix(srv.URL, "http://"),
		ReportInterval: time.Second,
		PollInterval:   time.Second,
		RateLimit:      2,
	}, nil, zap.NewNop())
	require.NoError(t, err)
	a.pollInterval = 10 * time.Millisecond
	a.reportInterval = 20 * time.Millisecond
	a.gauges["Marker"] = 1

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan struct{})
	go func() {
		defer close(done)
		a.Run(ctx)
	}()

	select {
	case <-slowArrived:
	case <-time.After(2 * time.Second):
		t.Fatal("батч со старым значением не дошёл до сервера")
	}

	a.mu.Lock()
	a.gauges["Marker"] = 2
	a.mu.Unlock()
	cancel()

	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("агент не остановился по отмене контекста")
	}

	got, err := store.Gauge(t.Context(), "Marker")
	require.NoError(t, err)
	assert.Equal(t, 2.0, got, "старый батч перезаписал последний снимок")
}

func TestRunGivesUpAfterShutdownTimeout(t *testing.T) {
	hang := make(chan struct{})
	srv := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {
		<-hang
	}))
	defer srv.Close()
	defer close(hang)

	a := newAgent(t, srv.URL, "")
	a.reportInterval = time.Hour
	a.shutdownTimeout = 100 * time.Millisecond

	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	start := time.Now()
	a.Run(ctx)

	assert.Less(t, time.Since(start), 2*time.Second, "зависший сервер держит агента дольше срока остановки")
	key, delta := a.unconfirmed()
	assert.NotEmpty(t, key)
	assert.Positive(t, delta, "неотправленные опросы должны остаться неподтверждёнными, а не пропасть")
}
