package grpcserver

import (
	"context"
	"errors"
	"net"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"

	"github.com/mgfan1/go-metrics/internal/middleware"
	pb "github.com/mgfan1/go-metrics/internal/proto"
	"github.com/mgfan1/go-metrics/internal/realip"
)

const shutdownTimeout = 5 * time.Second

// Server обслуживает gRPC-вызовы до отмены контекста.
type Server struct {
	addr            string
	grpc            *grpc.Server
	log             *zap.Logger
	shutdownTimeout time.Duration
}

// New создаёт gRPC-сервер на адресе addr с сервисом metrics, нулевая trust.Subnet отключает проверку подсети.
func New(addr string, metrics pb.MetricsServer, trust realip.Trust, log *zap.Logger) *Server {
	srv := grpc.NewServer(
		grpc.MaxRecvMsgSize(middleware.MaxBodySize),
		grpc.ChainUnaryInterceptor(Logging(log), Recovery(log), TrustedSubnet(trust, log)),
	)
	pb.RegisterMetricsServer(srv, metrics)

	return &Server{addr: addr, grpc: srv, log: log, shutdownTimeout: shutdownTimeout}
}

// Run принимает вызовы до отмены ctx, затем штатно останавливает сервер и возвращается после выхода всех обработчиков.
func (s *Server) Run(ctx context.Context) error {
	lis, err := net.Listen("tcp", s.addr)
	if err != nil {
		return err
	}

	return s.serve(ctx, lis)
}

func (s *Server) serve(ctx context.Context, lis net.Listener) error {
	stopped := make(chan struct{})

	go func() {
		<-ctx.Done()
		s.log.Info("gRPC-сервер останавливается, дожидаюсь начатых вызовов", zap.String("cause", context.Cause(ctx).Error()))

		force := time.AfterFunc(s.shutdownTimeout, func() {
			s.log.Warn("вызовы не завершились за срок остановки, закрываю соединения и жду выхода обработчиков", zap.Duration("timeout", s.shutdownTimeout))
			s.grpc.Stop()
		})
		defer force.Stop()

		s.grpc.GracefulStop()
		close(stopped)
	}()

	s.log.Info("gRPC-сервер метрик запущен", zap.Stringer("address", lis.Addr()))

	if err := s.grpc.Serve(lis); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
		return err
	}
	<-stopped

	return nil
}
