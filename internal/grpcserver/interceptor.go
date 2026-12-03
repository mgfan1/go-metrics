package grpcserver

import (
	"context"
	"net/netip"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/metadata"
	"google.golang.org/grpc/status"

	"github.com/mgfan1/go-metrics/internal/realip"
)

// Logging возвращает перехватчик, который пишет в лог метод, код ответа и время обработки каждого вызова.
func Logging(log *zap.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		start := time.Now()

		resp, err := handler(ctx, req)

		log.Info("обработан вызов",
			zap.String("method", info.FullMethod),
			zap.Duration("duration", time.Since(start)),
			zap.Stringer("code", status.Code(err)),
		)

		return resp, err
	}
}

// Recovery возвращает перехватчик, который превращает панику обработчика в ошибку с кодом Internal.
// grpc-go паники не перехватывает, и без него паника в одном вызове остановила бы весь процесс вместе с HTTP-сервером.
func Recovery(log *zap.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (resp any, err error) {
		defer func() {
			if r := recover(); r != nil {
				log.Error("паника при обработке вызова", zap.String("method", info.FullMethod), zap.Any("panic", r), zap.Stack("stack"))
				err = status.Error(codes.Internal, "внутренняя ошибка сервера")
			}
		}()

		return handler(ctx, req)
	}
}

// TrustedSubnet возвращает перехватчик, который пропускает вызовы с IP из метаданных x-real-ip внутри subnet, остальные отклоняет кодом PermissionDenied, нулевой subnet проверку отключает.
func TrustedSubnet(subnet netip.Prefix, log *zap.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if !subnet.IsValid() {
			return handler(ctx, req)
		}

		var ip string
		if values := metadata.ValueFromIncomingContext(ctx, realip.MetadataKey); len(values) > 0 {
			ip = values[0]
		}

		if !realip.Allowed(subnet, ip) {
			log.Warn("вызов не из доверенной подсети", zap.String("ip", ip), zap.String("method", info.FullMethod))
			return nil, status.Error(codes.PermissionDenied, "агент не из доверенной подсети")
		}

		return handler(ctx, req)
	}
}
