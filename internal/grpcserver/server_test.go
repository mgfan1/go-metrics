package grpcserver

import (
	"context"
	"errors"
	"math"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/mock"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"go.uber.org/zap/zaptest/observer"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"
	"google.golang.org/protobuf/proto"

	"github.com/mgfan1/go-metrics/internal/audit"
	"github.com/mgfan1/go-metrics/internal/idempotency"
	"github.com/mgfan1/go-metrics/internal/middleware"
	pb "github.com/mgfan1/go-metrics/internal/proto"
	"github.com/mgfan1/go-metrics/internal/realip"
	"github.com/mgfan1/go-metrics/internal/storage"
	"github.com/mgfan1/go-metrics/internal/storage/mocks"
)

func dial(t *testing.T, service pb.MetricsServer, trust realip.Trust) pb.MetricsClient {
	t.Helper()

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	srv := New("", service, trust, zap.NewNop())

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- srv.serve(ctx, lis) }()
	t.Cleanup(func() {
		cancel()
		assert.NoError(t, <-done)
	})

	return client(t, lis.Addr().String())
}

func client(t *testing.T, addr string) pb.MetricsClient {
	t.Helper()

	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	t.Cleanup(func() { _ = conn.Close() })

	return pb.NewMetricsClient(conn)
}

func gauge(id string, value float64) *pb.Metric {
	return pb.Metric_builder{Id: id, Type: pb.Metric_GAUGE, Value: proto.Float64(value)}.Build()
}

func counter(id string, delta int64) *pb.Metric {
	return pb.Metric_builder{Id: id, Type: pb.Metric_COUNTER, Delta: proto.Int64(delta)}.Build()
}

func request(metrics ...*pb.Metric) *pb.UpdateMetricsRequest {
	return pb.UpdateMetricsRequest_builder{Metrics: metrics}.Build()
}

func TestUpdateMetricsStoresBatch(t *testing.T) {
	store := storage.NewMemStorage()
	client := dial(t, NewMetricsService(store, nil, zap.NewNop()), realip.Trust{})

	for range 2 {
		_, err := client.UpdateMetrics(t.Context(), request(gauge("Alloc", 1.5), counter("PollCount", 3)))
		require.NoError(t, err)
	}

	v, err := store.Gauge(t.Context(), "Alloc")
	require.NoError(t, err)
	assert.Equal(t, 1.5, v)

	d, err := store.Counter(t.Context(), "PollCount")
	require.NoError(t, err)
	assert.Equal(t, int64(6), d)
}

func TestUpdateMetricsStoresZero(t *testing.T) {
	store := storage.NewMemStorage()
	require.NoError(t, store.UpdateGauge(t.Context(), "Alloc", 1.5))
	client := dial(t, NewMetricsService(store, nil, zap.NewNop()), realip.Trust{})

	_, err := client.UpdateMetrics(t.Context(), request(gauge("Alloc", 0), counter("PollCount", 0)))
	require.NoError(t, err)

	v, err := store.Gauge(t.Context(), "Alloc")
	require.NoError(t, err)
	assert.Zero(t, v)

	d, err := store.Counter(t.Context(), "PollCount")
	require.NoError(t, err)
	assert.Zero(t, d)
}

func TestUpdateMetricsSkipsAppliedKey(t *testing.T) {
	store := storage.NewMemStorage()
	spy := &spyAuditor{}
	client := dial(t, NewMetricsService(store, spy, zap.NewNop()), realip.Trust{})

	ctx := metadata.AppendToOutgoingContext(t.Context(), idempotency.MetadataKey, "batch-1")
	for range 2 {
		_, err := client.UpdateMetrics(ctx, request(counter("PollCount", 3)))
		require.NoError(t, err, "на повтор сервер отвечает так же, как на первый вызов")
	}

	d, err := store.Counter(t.Context(), "PollCount")
	require.NoError(t, err)
	assert.Equal(t, int64(3), d)
	assert.Len(t, spy.all(), 1, "повтор не применялся, и аудиту о нём сообщать нечего")
}

func TestUpdateMetricsRejectsLongKey(t *testing.T) {
	store := storage.NewMemStorage()
	client := dial(t, NewMetricsService(store, nil, zap.NewNop()), realip.Trust{})

	ctx := metadata.AppendToOutgoingContext(t.Context(), idempotency.MetadataKey, strings.Repeat("k", idempotency.MaxLen+1))
	_, err := client.UpdateMetrics(ctx, request(counter("PollCount", 3)))
	assert.Equal(t, codes.InvalidArgument, status.Code(err))

	_, err = store.Counter(t.Context(), "PollCount")
	assert.ErrorIs(t, err, storage.ErrNotFound)
}

func TestUpdateMetricsRejectsBadMetric(t *testing.T) {
	cases := []struct {
		name   string
		metric *pb.Metric
	}{
		{"нет имени", gauge("", 1)},
		{"неизвестный тип", pb.Metric_builder{Id: "Alloc", Type: pb.Metric_MType(7)}.Build()},
		{"gauge равен NaN", gauge("Alloc", math.NaN())},
		{"gauge равен бесконечности", gauge("Alloc", math.Inf(1))},
		{"gauge без значения", pb.Metric_builder{Id: "Alloc", Type: pb.Metric_GAUGE}.Build()},
		{"counter без значения", pb.Metric_builder{Id: "Polls", Type: pb.Metric_COUNTER}.Build()},
		{"gauge со значением counter", pb.Metric_builder{Id: "Alloc", Type: pb.Metric_GAUGE, Delta: proto.Int64(1)}.Build()},
		{"нет ни типа, ни значения", pb.Metric_builder{Id: "Alloc"}.Build()},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			store := storage.NewMemStorage()
			client := dial(t, NewMetricsService(store, nil, zap.NewNop()), realip.Trust{})

			_, err := client.UpdateMetrics(t.Context(), request(counter("PollCount", 1), c.metric))
			assert.Equal(t, codes.InvalidArgument, status.Code(err))

			_, err = store.Counter(t.Context(), "PollCount")
			assert.ErrorIs(t, err, storage.ErrNotFound, "батч применился частично")
		})
	}
}

func TestUpdateMetricsStoreFailure(t *testing.T) {
	store := mocks.NewRepository(t)
	store.On("UpdateBatch", mock.Anything, mock.Anything, mock.Anything).Return(false, errors.New("база упала"))
	client := dial(t, NewMetricsService(store, nil, zap.NewNop()), realip.Trust{})

	_, err := client.UpdateMetrics(t.Context(), request(gauge("Alloc", 1)))
	assert.Equal(t, codes.Internal, status.Code(err))
}

func TestUpdateMetricsCanceled(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	store := mocks.NewRepository(t)
	store.On("UpdateBatch", mock.Anything, mock.Anything, mock.Anything).Return(false, context.Canceled)

	_, err := NewMetricsService(store, nil, zap.NewNop()).UpdateMetrics(ctx, request(gauge("Alloc", 1)))
	assert.Equal(t, codes.Canceled, status.Code(err), "отмена клиентом не должна выглядеть как сбой сервера")
}

type spyAuditor struct {
	mu     sync.Mutex
	events []audit.Event
}

func (s *spyAuditor) Publish(e audit.Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.events = append(s.events, e)
}

func (s *spyAuditor) all() []audit.Event {
	s.mu.Lock()
	defer s.mu.Unlock()
	return append([]audit.Event(nil), s.events...)
}

func TestUpdateMetricsAudits(t *testing.T) {
	spy := &spyAuditor{}
	client := dial(t, NewMetricsService(storage.NewMemStorage(), spy, zap.NewNop()), realip.Trust{})

	_, err := client.UpdateMetrics(t.Context(), request(gauge("Alloc", 1), counter("PollCount", 1)))
	require.NoError(t, err)

	events := spy.all()
	require.Len(t, events, 1)
	assert.Equal(t, []string{"Alloc", "PollCount"}, events[0].Metrics)
	assert.Equal(t, "127.0.0.1", events[0].IPAddress)
	assert.NotZero(t, events[0].TS)
}

func TestRecoveryKeepsServerAlive(t *testing.T) {
	client := dial(t, NewMetricsService(nil, nil, zap.NewNop()), realip.Trust{})

	for range 2 {
		_, err := client.UpdateMetrics(t.Context(), request(gauge("Alloc", 1)))
		assert.Equal(t, codes.Internal, status.Code(err))
	}
}

func TestTrustedSubnetInterceptor(t *testing.T) {
	subnet := netip.MustParsePrefix("10.0.0.0/8")
	loopback := netip.MustParsePrefix("127.0.0.0/8")

	cases := []struct {
		name  string
		trust realip.Trust
		ip    string
		want  codes.Code
	}{
		{"агент из подсети", realip.Trust{Subnet: loopback}, "", codes.OK},
		{"агент вне подсети", realip.Trust{Subnet: subnet}, "", codes.PermissionDenied},
		{"x-real-ip без прокси не учитывается", realip.Trust{Subnet: subnet}, "10.1.2.3", codes.PermissionDenied},
		{"агент из подсети за прокси", realip.Trust{Subnet: subnet, Proxy: loopback}, "10.1.2.3", codes.OK},
		{"агент вне подсети за прокси", realip.Trust{Subnet: subnet, Proxy: loopback}, "192.168.1.10", codes.PermissionDenied},
		{"прокси не передал адрес", realip.Trust{Subnet: subnet, Proxy: loopback}, "", codes.PermissionDenied},
		{"проверка выключена", realip.Trust{}, "", codes.OK},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			store := storage.NewMemStorage()
			client := dial(t, NewMetricsService(store, nil, zap.NewNop()), c.trust)

			ctx := t.Context()
			if c.ip != "" {
				ctx = metadata.AppendToOutgoingContext(ctx, realip.MetadataKey, c.ip)
			}

			_, err := client.UpdateMetrics(ctx, request(gauge("Alloc", 1)))
			assert.Equal(t, c.want, status.Code(err))

			_, err = store.Gauge(t.Context(), "Alloc")
			if c.want == codes.OK {
				assert.NoError(t, err)
				return
			}
			assert.ErrorIs(t, err, storage.ErrNotFound)
		})
	}
}

func batchOfSize(t *testing.T, size int) *pb.UpdateMetricsRequest {
	t.Helper()

	name := strings.Repeat("a", size)
	overhead := proto.Size(request(gauge(name, 1))) - size
	req := request(gauge(name[:size-overhead], 1))
	require.Equal(t, size, proto.Size(req))

	return req
}

func TestMessageSizeLimit(t *testing.T) {
	cases := []struct {
		name string
		size int
		ip   string
		want codes.Code
	}{
		{"ровно предел", middleware.MaxBodySize, "10.1.2.3", codes.OK},
		{"на байт больше предела", middleware.MaxBodySize + 1, "10.1.2.3", codes.ResourceExhausted},
		{"больше предела и вне подсети", middleware.MaxBodySize + 1, "192.168.1.10", codes.ResourceExhausted},
	}

	trust := realip.Trust{Subnet: netip.MustParsePrefix("10.0.0.0/8"), Proxy: netip.MustParsePrefix("127.0.0.0/8")}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			client := dial(t, NewMetricsService(storage.NewMemStorage(), nil, zap.NewNop()), trust)
			ctx := metadata.AppendToOutgoingContext(t.Context(), realip.MetadataKey, c.ip)

			_, err := client.UpdateMetrics(ctx, batchOfSize(t, c.size))
			assert.Equal(t, c.want, status.Code(err))
		})
	}
}

func TestRunServesUntilCancel(t *testing.T) {
	core, logs := observer.New(zap.InfoLevel)
	store := storage.NewMemStorage()
	srv := New("127.0.0.1:0", NewMetricsService(store, nil, zap.NewNop()), realip.Trust{}, zap.New(core))

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- srv.Run(ctx) }()

	const started = "gRPC-сервер метрик запущен"
	require.Eventually(t, func() bool { return logs.FilterMessage(started).Len() > 0 }, 3*time.Second, 10*time.Millisecond)
	addr, ok := logs.FilterMessage(started).All()[0].ContextMap()["address"].(string)
	require.True(t, ok, "в логе старта нет адреса")

	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	require.NoError(t, err)
	defer conn.Close()

	_, err = pb.NewMetricsClient(conn).UpdateMetrics(t.Context(), request(gauge("Alloc", 2)))
	require.NoError(t, err)

	cancel()
	select {
	case err := <-done:
		assert.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("сервер не остановился после отмены контекста")
	}

	v, err := store.Gauge(t.Context(), "Alloc")
	require.NoError(t, err)
	assert.Equal(t, 2.0, v)
}

func TestServeAfterEarlyStop(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()

	srv := New("", NewMetricsService(storage.NewMemStorage(), nil, zap.NewNop()), realip.Trust{}, zap.NewNop())
	srv.grpc.GracefulStop()

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	assert.NoError(t, srv.serve(ctx, lis))
}

func TestRunFailsOnBusyAddress(t *testing.T) {
	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer lis.Close()

	srv := New(lis.Addr().String(), NewMetricsService(storage.NewMemStorage(), nil, zap.NewNop()), realip.Trust{}, zap.NewNop())
	assert.Error(t, srv.Run(t.Context()))
}

type stuckService struct {
	pb.UnimplementedMetricsServer

	honorCancel bool
	started     chan struct{}
	release     chan struct{}
	canceled    chan struct{}
	exited      chan struct{}
}

func newStuckService(honorCancel bool) *stuckService {
	return &stuckService{
		honorCancel: honorCancel,
		started:     make(chan struct{}),
		release:     make(chan struct{}),
		canceled:    make(chan struct{}),
		exited:      make(chan struct{}),
	}
}

func (s *stuckService) UpdateMetrics(ctx context.Context, _ *pb.UpdateMetricsRequest) (*pb.UpdateMetricsResponse, error) {
	defer close(s.exited)
	close(s.started)

	if s.honorCancel {
		select {
		case <-ctx.Done():
			close(s.canceled)
			return nil, status.FromContextError(ctx.Err()).Err()
		case <-s.release:
		}
	} else {
		<-s.release
	}

	return &pb.UpdateMetricsResponse{}, nil
}

func startStuck(t *testing.T, service *stuckService, timeout time.Duration) (stopped <-chan error, callErr <-chan error) {
	t.Helper()

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	srv := New("", service, realip.Trust{}, zap.NewNop())
	srv.shutdownTimeout = timeout

	ctx, cancel := context.WithCancel(t.Context())
	done := make(chan error, 1)
	go func() { done <- srv.serve(ctx, lis) }()

	c := client(t, lis.Addr().String())
	call := make(chan error, 1)
	go func() {
		_, err := c.UpdateMetrics(context.WithoutCancel(t.Context()), request(gauge("Alloc", 1)))
		call <- err
	}()

	select {
	case <-service.started:
	case <-time.After(3 * time.Second):
		t.Fatal("вызов не дошёл до обработчика")
	}
	cancel()

	return done, call
}

func TestStopCancelsCallsAfterTimeout(t *testing.T) {
	service := newStuckService(true)
	stopped, callErr := startStuck(t, service, 100*time.Millisecond)

	select {
	case err := <-stopped:
		require.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("сервер не остановился после срока")
	}

	select {
	case <-service.canceled:
	default:
		t.Fatal("serve вернулся, а контекст вызова так и не отменён")
	}
	select {
	case <-service.exited:
	default:
		t.Fatal("serve вернулся раньше, чем вышел обработчик")
	}

	select {
	case err := <-callErr:
		assert.Error(t, err, "незавершённый вызов клиент должен увидеть как ошибку")
	case <-time.After(3 * time.Second):
		t.Fatal("клиент не получил ответ")
	}
}

func TestStopWaitsForHandlerIgnoringCancel(t *testing.T) {
	service := newStuckService(false)
	stopped, _ := startStuck(t, service, 50*time.Millisecond)

	select {
	case <-stopped:
		t.Fatal("serve вернулся, пока обработчик ещё работает")
	case <-time.After(300 * time.Millisecond):
	}

	close(service.release)

	select {
	case err := <-stopped:
		assert.NoError(t, err)
	case <-time.After(3 * time.Second):
		t.Fatal("сервер не остановился после выхода обработчика")
	}
}
