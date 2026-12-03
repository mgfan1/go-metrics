// Package grpcserver принимает метрики от агентов по gRPC.
package grpcserver

import (
	"context"
	"net"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/peer"
	"google.golang.org/grpc/status"

	"github.com/mgfan1/go-metrics/internal/audit"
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
	metrics := make([]models.Metrics, 0, len(req.GetMetrics()))
	for _, m := range req.GetMetrics() {
		metric := toModel(m)
		if err := metric.Validate(); err != nil {
			return nil, status.Errorf(codes.InvalidArgument, "метрика %q: %v", metric.ID, err)
		}
		metrics = append(metrics, metric)
	}

	if err := s.store.UpdateBatch(ctx, metrics); err != nil {
		// отмену и истёкший срок клиент должен увидеть как есть, а не как сбой сервера
		if ctx.Err() != nil {
			return nil, status.FromContextError(ctx.Err()).Err()
		}
		s.log.Warn("не сохранил метрики", zap.Error(err))
		return nil, status.Error(codes.Internal, "не удалось сохранить метрики")
	}

	s.audit(ctx, metrics)

	return &pb.UpdateMetricsResponse{}, nil
}

// toModel переводит метрику gRPC в модель сервера. Для типа вне enum MType остаётся пустым, и такую метрику отклонит проверка.
func toModel(m *pb.Metric) models.Metrics {
	metric := models.Metrics{ID: m.GetId()}

	switch m.GetType() {
	case pb.Metric_GAUGE:
		value := m.GetValue()
		metric.MType, metric.Value = models.Gauge, &value
	case pb.Metric_COUNTER:
		delta := m.GetDelta()
		metric.MType, metric.Delta = models.Counter, &delta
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
	p, ok := peer.FromContext(ctx)
	if !ok || p.Addr == nil {
		return ""
	}

	host, _, err := net.SplitHostPort(p.Addr.String())
	if err != nil {
		return p.Addr.String()
	}
	return host
}
