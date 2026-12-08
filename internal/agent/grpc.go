package agent

import (
	"context"
	"fmt"
	"net"
	"time"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/mgfan1/go-metrics/internal/idempotency"
	models "github.com/mgfan1/go-metrics/internal/model"
	pb "github.com/mgfan1/go-metrics/internal/proto"
	"github.com/mgfan1/go-metrics/internal/realip"
)

type grpcTransport struct {
	conn    *grpc.ClientConn
	client  pb.MetricsClient
	timeout time.Duration
}

func newGRPCTransport(addr string) (*grpcTransport, error) {
	dialer := &realip.Dialer{}

	conn, err := grpc.NewClient(addr,
		grpc.WithTransportCredentials(insecure.NewCredentials()),
		grpc.WithContextDialer(func(ctx context.Context, address string) (net.Conn, error) {
			return dialer.DialContext(ctx, "tcp", address)
		}),
		grpc.WithPerRPCCredentials(realIPMetadata{dialer: dialer}),
	)
	if err != nil {
		return nil, fmt.Errorf("клиент gRPC для %s: %w", addr, err)
	}

	return &grpcTransport{conn: conn, client: pb.NewMetricsClient(conn), timeout: requestTimeout}, nil
}

// метаданные grpc-go запрашивает уже после открытия соединения, поэтому dialer знает его адрес
type realIPMetadata struct {
	dialer *realip.Dialer
}

func (m realIPMetadata) GetRequestMetadata(context.Context, ...string) (map[string]string, error) {
	ip := m.dialer.Addr()
	if !ip.IsValid() {
		return nil, nil
	}
	return map[string]string{realip.MetadataKey: ip.String()}, nil
}

func (realIPMetadata) RequireTransportSecurity() bool {
	return false
}

func (t *grpcTransport) send(ctx context.Context, key string, batch []models.Metrics) error {
	metrics := make([]*pb.Metric, 0, len(batch))
	for _, m := range batch {
		metric := pb.Metric_builder{Id: m.ID}

		switch m.MType {
		case models.Gauge:
			metric.Type = pb.Metric_GAUGE
			metric.Value = m.Value
		case models.Counter:
			metric.Type = pb.Metric_COUNTER
			metric.Delta = m.Delta
		default:
			return fmt.Errorf("неизвестный тип метрики %q у %s", m.MType, m.ID)
		}

		metrics = append(metrics, metric.Build())
	}

	ctx, cancel := context.WithTimeout(ctx, t.timeout)
	defer cancel()

	if key != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, idempotency.MetadataKey, key)
	}

	_, err := t.client.UpdateMetrics(ctx, pb.UpdateMetricsRequest_builder{Metrics: metrics}.Build())
	return err
}

func (t *grpcTransport) retriable(err error) bool {
	switch status.Code(err) {
	case codes.Unavailable, codes.DeadlineExceeded:
		return true
	default:
		return false
	}
}

func (t *grpcTransport) close() {
	_ = t.conn.Close()
}
