// Package grpcserver принимает метрики от агентов по gRPC.
package grpcserver

import (
	"context"
	"net"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/mgfan1/go-metrics/internal/audit"
	"github.com/mgfan1/go-metrics/internal/idempotency"
	models "github.com/mgfan1/go-metrics/internal/model"
	pb "github.com/mgfan1/go-metrics/internal/proto"
	"github.com/mgfan1/go-metrics/internal/storage"
)

// Auditor принимает события аудита полученных метрик.
type Auditor interface {
	// Publish передаёт событие на аудит без ожидания доставки.
	Publish(e audit.Event)
}

// MetricsService реализует gRPC-сервис Metrics поверх хранилища метрик.
type MetricsService struct {
	pb.UnimplementedMetricsServer

	store   storage.Repository
	auditor Auditor
	log     *zap.Logger
}

// NewMetricsService создаёт сервис поверх store, без auditor аудит выключен.
func NewMetricsService(store storage.Repository, auditor Auditor, log *zap.Logger) *MetricsService {
	return &MetricsService{store: store, auditor: auditor, log: log}
}

// UpdateMetrics сохраняет батч метрик целиком, при ошибке в любой метрике батч не применяется.
func (s *MetricsService) UpdateMetrics(ctx context.Context, req *pb.UpdateMetricsRequest) (*pb.UpdateMetricsResponse, error) {
	key := incoming(ctx, idempotency.MetadataKey)
	if len(key) > idempotency.MaxLen {
		return nil, status.Errorf(codes.InvalidArgument, "ключ батча длиннее %d символов", idempotency.MaxLen)
	}

	metrics := make([]models.Metrics, 0, len(req.GetMetrics()))
	for _, m := range req.GetMetrics() {
		metric := toModel(m)
		if err := metric.Validate(); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "метрика %q: %v", metric.ID, err)
		}
		metrics = append(metrics, metric)
	}

	applied, err := s.store.UpdateBatch(ctx, key, metrics)
	if err != nil {
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		s.log.Warn("не сохранил метрики", zap.Error(err))
		return nil, status.Error(codes.Internal, "не удалось сохранить метрики")
	}

	if applied {
		s.audit(ctx, metrics)
	} else {
		s.log.Info("батч с этим ключом уже применён, повтор пропущен", zap.String("key", key))
	}

	return &pb.UpdateMetricsResponse{}, nil
}

func toModel(m *pb.Metric) models.Metrics {
	metric := models.Metrics{ID: m.GetId()}

	switch m.GetType() {
	case pb.Metric_GAUGE:
		metric.MType = models.Gauge
		if m.HasValue() {
			value := m.GetValue()
			metric.Value = &value
		}
	case pb.Metric_COUNTER:
		metric.MType = models.Counter
		if m.HasDelta() {
			delta := m.GetDelta()
			metric.Delta = &delta
		}
	}

	return metric
}

func (s *MetricsService) audit(ctx context.Context, metrics []models.Metrics) {
	if s.auditor == nil || len(metrics) == 0 {
		return
	}

	names := make([]string, len(metrics))
	for i, m := range metrics {
		names[i] = m.ID
	}

	s.auditor.Publish(audit.Event{
		TS:        time.Now().Unix(),
		Metrics:   names,
		IPAddress: peerIP(ctx),
	})
}

func peerIP(ctx context.Context) string {
	addr := peerAddr(ctx)

	host, _, err := net.SplitHostPort(addr)
	if err != nil {
		return addr
	}
	return host
}

func peerAddr(ctx context.Context) string {
	p, ok := peer.FromContext(ctx)
	if !ok || p.Addr == nil {
		return ""
	}
	return p.Addr.String()
}

func incoming(ctx context.Context, name string) string {
	if values := metadata.ValueFromIncomingContext(ctx, name); len(values) > 0 {
		return values[0]
	}
	return ""
}
