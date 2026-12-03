package agent

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/mgfan1/go-metrics/internal/config"
	"github.com/mgfan1/go-metrics/internal/grpcserver"
	models "github.com/mgfan1/go-metrics/internal/model"
	pb "github.com/mgfan1/go-metrics/internal/proto"
	"github.com/mgfan1/go-metrics/internal/realip"
	"github.com/mgfan1/go-metrics/internal/storage"
)

type fakeMetrics struct {
	pb.UnimplementedMetricsServer

	mu       sync.Mutex
	requests []*pb.UpdateMetricsRequest
	ips      []string
}

func (f *fakeMetrics) UpdateMetrics(ctx context.Context, req *pb.UpdateMetricsRequest) (*pb.UpdateMetricsResponse, error) {
	md, _ := metadata.FromIncomingContext(ctx)

	f.mu.Lock()
	defer f.mu.Unlock()
	f.requests = append(f.requests, req)
	f.ips = append(f.ips, md.Get(realip.MetadataKey)...)

	return &pb.UpdateMetricsResponse{}, nil
}

func startGRPC(t *testing.T, service pb.MetricsServer, opts ...grpc.ServerOption) string {
	t.Helper()

	lis, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)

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
	require.NoError(t, a.transport.send(t.Context(), []models.Metrics{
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
	err := a.transport.send(t.Context(), []models.Metrics{{ID: "Latency", MType: "histogram", Value: &value}})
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
				grpc.ChainUnaryInterceptor(grpcserver.TrustedSubnet(c.subnet, zap.NewNop())))
			a := newGRPCAgent(t, addr)

			delta := int64(4)
			err := a.transport.send(t.Context(), []models.Metrics{{ID: "PollCount", MType: models.Counter, Delta: &delta}})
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
