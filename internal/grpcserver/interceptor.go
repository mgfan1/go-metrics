package grpcserver

import (
	"context"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"
	"google.golang.org/grpc/codes"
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

// TrustedSubnet возвращает перехватчик, который пропускает вызовы агентов из подсети trust.Subnet, остальные отклоняет кодом PermissionDenied.
func TrustedSubnet(trust realip.Trust, log *zap.Logger) grpc.UnaryServerInterceptor {
	return func(ctx context.Context, req any, info *grpc.UnaryServerInfo, handler grpc.UnaryHandler) (any, error) {
		if !trust.Subnet.IsValid() {
			return handler(ctx, req)
		}

		remote, forwarded := peerAddr(ctx), incoming(ctx, realip.MetadataKey)

		agent, err := trust.Agent(remote, forwarded)
		if err != nil || !trust.Subnet.Contains(agent) {
			log.Warn("вызов не из доверенной подсети",
				zap.String("remote", remote),
				zap.String("x_real_ip", forwarded),
				zap.String("method", info.FullMethod),
				zap.Error(err),
			)
			return nil, status.Error(codes.PermissionDenied, "агент не из доверенной подсети")
		}

		return handler(ctx, req)
	}
}
