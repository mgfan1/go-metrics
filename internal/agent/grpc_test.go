package agent

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/mgfan1/go-metrics/internal/config"
	"github.com/mgfan1/go-metrics/internal/grpcserver"
	"github.com/mgfan1/go-metrics/internal/idempotency"
	models "github.com/mgfan1/go-metrics/internal/model"
	pb "github.com/mgfan1/go-metrics/internal/proto"
	"github.com/mgfan1/go-metrics/internal/realip"
	"github.com/mgfan1/go-metrics/internal/retry"
	"github.com/mgfan1/go-metrics/internal/storage"
)

type fakeMetrics struct {
	pb.UnimplementedMetricsServer

	mu       sync.Mutex
	requests []*pb.UpdateMetricsRequest
	ips      []string
	keys     []string
	peers    []string
}

func (f *fakeMetrics) UpdateMetrics(ctx context.Context, req *pb.UpdateMetricsRequest) (*pb.UpdateMetricsResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)

	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req)
	f.ips = append(f.ips, md.Get(realip.MetadataKey)...)
	f.keys = append(f.keys, md.Get(idempotency.MetadataKey)...)
	if p, ok := peer.FromContext(ctx); ok {
		f.peers = append(f.peers, p.Addr.String())
	}

	return &pb.UpdateMetricsResponse{}, nil
}

func startGRPC(t *testing.T, service pb.MetricsServer, opts ...grpc.ServerOption) string {
	t.Helper()

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

	return serveGRPC(t, lis, service, opts...)
}

func serveGRPC(t *testing.T, lis net.Listener, service pb.MetricsServer, opts ...grpc.ServerOption) string {
	t.Helper()

	srv := grpc.NewServer(opts...)
	pb.RegisterMetricsServer(srv, service)
	go func() { _ = srv.Serve(lis) }()
	t.Cleanup(srv.Stop)

	return lis.Addr().String()
}

func newGRPCAgent(t *testing.T, addr string) *Agent {
	t.Helper()

	a, err := New(config.Agent{
		Addr:           "localhost:8080",
		ReportInterval: time.Second,
		PollInterval:   time.Second,
		RateLimit:      1,
		Protocol:       config.ProtocolGRPC,
		GRPCAddr:       addr,
	}, nil, zap.NewNop())
	require.NoError(t, err)
	t.Cleanup(a.transport.close)

	return a
}

func TestGRPCTransportSendsBatch(t *testing.T) {
	fake := &fakeMetrics{}
	a := newGRPCAgent(t, startGRPC(t, fake))

	value, delta := 1.5, int64(3)
	require.NoError(t, a.transport.send(t.Context(), "", []models.Metrics{
		{ID: "Alloc", MType: models.Gauge, Value: &value},
		{ID: "PollCount", MType: models.Counter, Delta: &delta},
	}))

	fake.mu.Lock()
	defer fake.mu.Unlock()

	require.Len(t, fake.requests, 1)
	got := fake.requests[0].GetMetrics()
	require.Len(t, got, 2)

	assert.Equal(t, "Alloc", got[0].GetId())
	assert.Equal(t, pb.Metric_GAUGE, got[0].GetType())
	assert.Equal(t, 1.5, got[0].GetValue())

	assert.Equal(t, "PollCount", got[1].GetId())
	assert.Equal(t, pb.Metric_COUNTER, got[1].GetType())
	assert.Equal(t, int64(3), got[1].GetDelta())

	assert.Equal(t, []string{"127.0.0.1"}, fake.ips)
}

func TestGRPCTransportRejectsUnknownType(t *testing.T) {
	fake := &fakeMetrics{}
	a := newGRPCAgent(t, startGRPC(t, fake))

	value := 1.0
	err := a.transport.send(t.Context(), "", []models.Metrics{{ID: "Latency", MType: "histogram", Value: &value}})
	require.Error(t, err)

	fake.mu.Lock()
	defer fake.mu.Unlock()
	assert.Empty(t, fake.requests)
}

func TestNewRejectsUnknownProtocol(t *testing.T) {
	_, err := New(config.Agent{Protocol: "udp", RateLimit: 1}, nil, zap.NewNop())
	assert.Error(t, err)
}

func TestGRPCRetriable(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"сервер недоступен", status.Error(codes.Unavailable, "connection refused"), true},
		{"истёк срок вызова", status.Error(codes.DeadlineExceeded, "deadline exceeded"), true},
		{"агент не из доверенной подсети", status.Error(codes.PermissionDenied, "denied"), false},
		{"плохая метрика", status.Error(codes.InvalidArgument, "bad"), false},
		{"не ошибка gRPC", errors.New("неизвестный тип метрики"), false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, (&grpcTransport{}).retriable(c.err))
		})
	}
}

func TestAgentSendsToRealGRPCServer(t *testing.T) {
	cases := []struct {
		name   string
		subnet netip.Prefix
		want   codes.Code
	}{
		{"агент в доверенной подсети", netip.MustParsePrefix("127.0.0.0/8"), codes.OK},
		{"агент вне доверенной подсети", netip.MustParsePrefix("10.0.0.0/8"), codes.PermissionDenied},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			store := storage.NewMemStorage()
			addr := startGRPC(t, grpcserver.NewMetricsService(store, nil, zap.NewNop()),
				grpc.ChainUnaryInterceptor(grpcserver.TrustedSubnet(realip.Trust{Subnet: c.subnet}, zap.NewNop())))
			a := newGRPCAgent(t, addr)

			delta := int64(4)
			err := a.transport.send(t.Context(), "", []models.Metrics{{ID: "PollCount", MType: models.Counter, Delta: &delta}})
			assert.Equal(t, c.want, status.Code(err))

			total, readErr := store.Counter(t.Context(), "PollCount")
			if c.want == codes.OK {
				require.NoError(t, readErr)
				assert.Equal(t, int64(4), total)
				return
			}
			assert.ErrorIs(t, readErr, storage.ErrNotFound)
		})
	}
}

func TestGRPCTransportSendsZeroWithPresence(t *testing.T) {
	fake := &fakeMetrics{}
	a := newGRPCAgent(t, startGRPC(t, fake))

	value, delta := 0.0, int64(0)
	require.NoError(t, a.transport.send(t.Context(), "", []models.Metrics{
		{ID: "Alloc", MType: models.Gauge, Value: &value},
		{ID: "PollCount", MType: models.Counter, Delta: &delta},
	}))

	fake.mu.Lock()
	defer fake.mu.Unlock()

	require.Len(t, fake.requests, 1)
	got := fake.requests[0].GetMetrics()
	require.Len(t, got, 2)

	assert.True(t, got[0].HasValue(), "нулевой gauge пришёл без значения")
	assert.Zero(t, got[0].GetValue())
	assert.True(t, got[1].HasDelta(), "нулевой counter пришёл без значения")
	assert.Zero(t, got[1].GetDelta())
}

func TestGRPCTransportSendsKey(t *testing.T) {
	fake := &fakeMetrics{}
	a := newGRPCAgent(t, startGRPC(t, fake))

	delta := int64(1)
	batch := []models.Metrics{{ID: "PollCount", MType: models.Counter, Delta: &delta}}
	require.NoError(t, a.transport.send(t.Context(), "batch-1", batch))
	require.NoError(t, a.transport.send(t.Context(), "", batch))

	fake.mu.Lock()
	defer fake.mu.Unlock()
	assert.Equal(t, []string{"batch-1"}, fake.keys, "ключ уходит только с батчем, у которого он есть")
}

type slowService struct {
	pb.MetricsServer

	calls atomic.Int32
	delay time.Duration
}

func (s *slowService) UpdateMetrics(ctx context.Context, req *pb.UpdateMetricsRequest) (*pb.UpdateMetricsResponse, error) {
	resp, err := s.MetricsServer.UpdateMetrics(ctx, req)
	if s.calls.Add(1) == 1 {
		time.Sleep(s.delay)
	}
	return resp, err
}

func TestGRPCRetryAfterDeadlineDoesNotDoubleCount(t *testing.T) {
	store := storage.NewMemStorage()
	slow := &slowService{MetricsServer: grpcserver.NewMetricsService(store, nil, zap.NewNop()), delay: 300 * time.Millisecond}

	a := newGRPCAgent(t, startGRPC(t, slow))
	a.transport.(*grpcTransport).timeout = 100 * time.Millisecond
	a.retrier = retry.New(zap.NewNop(), time.Millisecond, time.Millisecond)
	a.poll()
	a.poll()
	a.deliver(t.Context(), a.snapshot(), a.log)

	assert.GreaterOrEqual(t, slow.calls.Load(), int32(2), "после DeadlineExceeded агент должен был повторить вызов")

	got, err := store.Counter(t.Context(), "PollCount")
	require.NoError(t, err)
	assert.Equal(t, int64(2), got, "повтор с тем же ключом сервер не должен применять второй раз")

	key, _ := a.unconfirmed()
	assert.Empty(t, key)
}

func TestGRPCRealIPMatchesConnection(t *testing.T) {
	requireDualStackLocalhost(t)

	lis, err := net.Listen("tcp6", "[::1]:0")
	if err != nil {
		t.Skipf("не слушается [::1]: %v", err)
	}

	fake := &fakeMetrics{}
	_, port, err := net.SplitHostPort(serveGRPC(t, lis, fake))
	require.NoError(t, err)

	a := newGRPCAgent(t, net.JoinHostPort("localhost", port))
	delta := int64(1)
	require.NoError(t, a.transport.send(t.Context(), "", []models.Metrics{{ID: "PollCount", MType: models.Counter, Delta: &delta}}))

	fake.mu.Lock()
	defer fake.mu.Unlock()

	require.Len(t, fake.peers, 1)
	peerAddr, err := netip.ParseAddrPort(fake.peers[0])
	require.NoError(t, err)
	assert.Equal(t, netip.IPv6Loopback(), peerAddr.Addr())
	assert.Equal(t, []string{"::1"}, fake.ips)
}
