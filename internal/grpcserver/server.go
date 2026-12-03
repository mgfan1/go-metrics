package grpcserver

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"time"

	"go.uber.org/zap"
	"google.golang.org/grpc"

	"github.com/mgfan1/go-metrics/internal/middleware"
	pb "github.com/mgfan1/go-metrics/internal/proto"
)

const shutdownTimeout = 5 * time.Second

// Server обслуживает gRPC-вызовы до отмены контекста.
type Server struct {
	addr string
	grpc *grpc.Server
	log  *zap.Logger
}

// New создаёт gRPC-сервер на адресе addr с сервисом metrics, логированием вызовов, перехватом паник и проверкой доверенной подсети, нулевой subnet её отключает.
// Сообщение больше middleware.MaxBodySize сервер отклоняет кодом ResourceExhausted: предел тот же, что у тела HTTP-запроса.
func New(addr string, metrics pb.MetricsServer, subnet netip.Prefix, log *zap.Logger) *Server {
	srv := grpc.NewServer(
		grpc.MaxRecvMsgSize(middleware.MaxBodySize),
		grpc.ChainUnaryInterceptor(Logging(log), Recovery(log), TrustedSubnet(subnet, log)),
	)
	pb.RegisterMetricsServer(srv, metrics)

	return &Server{addr: addr, grpc: srv, log: log}
}

// Run принимает вызовы до отмены ctx, затем до 5 сек ждёт начатые вызовы и останавливает сервер.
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

		force := time.AfterFunc(shutdownTimeout, s.grpc.Stop)
		defer force.Stop()

		s.grpc.GracefulStop()
		close(stopped)
	}()

	s.log.Info("gRPC-сервер метрик запущен", zap.Stringer("address", lis.Addr()))

	// при ранней отмене ctx остановка успевает раньше Serve, и тот возвращает ErrServerStopped
	if err := s.grpc.Serve(lis); err != nil && !errors.Is(err, grpc.ErrServerStopped) {
		return err
	}
	<-stopped

	return nil
}
