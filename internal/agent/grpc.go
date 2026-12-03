package agent

import (
	"context"
	"fmt"

	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/credentials/insecure"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	models "github.com/mgfan1/go-metrics/internal/model"
	pb "github.com/mgfan1/go-metrics/internal/proto"
	"github.com/mgfan1/go-metrics/internal/realip"
)

type grpcTransport struct {
	conn   *grpc.ClientConn
	client pb.MetricsClient
	realIP string
}

func newGRPCTransport(addr, realIP string) (*grpcTransport, error) {
	conn, err := grpc.NewClient(addr, grpc.WithTransportCredentials(insecure.NewCredentials()))
	if err != nil {
		return nil, fmt.Errorf("клиент gRPC для %s: %w", addr, err)
	}

	return &grpcTransport{conn: conn, client: pb.NewMetricsClient(conn), realIP: realIP}, nil
}

func (t *grpcTransport) send(ctx context.Context, batch []models.Metrics) error {
	metrics := make([]*pb.Metric, 0, len(batch))
	for _, m := range batch {
		metric := pb.Metric_builder{Id: m.ID}

		switch m.MType {
		case models.Gauge:
			metric.Type = pb.Metric_GAUGE
			if m.Value != nil {
				metric.Value = *m.Value
			}
		case models.Counter:
			metric.Type = pb.Metric_COUNTER
			if m.Delta != nil {
				metric.Delta = *m.Delta
			}
		default:
			return fmt.Errorf("неизвестный тип метрики %q у %s", m.MType, m.ID)
		}

		metrics = append(metrics, metric.Build())
	}

	ctx, cancel := context.WithTimeout(ctx, requestTimeout)
	defer cancel()

	if t.realIP != "" {
		ctx = metadata.AppendToOutgoingContext(ctx, realip.MetadataKey, t.realIP)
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
