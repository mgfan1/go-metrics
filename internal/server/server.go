// Package server запускает HTTP-сервер и штатно останавливает его по отмене контекста.
package server

import (
	"context"
	"errors"
	"net"
	"net/http"
	"sync"
	"time"

	"go.uber.org/zap"
)

const shutdownTimeout = 5 * time.Second

// Server обслуживает HTTP-запросы до отмены контекста.
type Server struct {
	http            *http.Server
	log             *zap.Logger
	shutdownTimeout time.Duration
	cancelRequests  context.CancelFunc
	handlers        sync.RWMutex
}

// New создаёт сервер на адресе addr с обработчиком handler.
func New(addr string, handler http.Handler, log *zap.Logger) *Server {
	base, cancel := context.WithCancel(context.Background())

	s := &Server{log: log, shutdownTimeout: shutdownTimeout, cancelRequests: cancel}
	s.http = &http.Server{
		Addr: addr,
		Handler: http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.handlers.RLock()
			defer s.handlers.RUnlock()
			handler.ServeHTTP(w, r)
		}),
		BaseContext: func(net.Listener) context.Context { return base },
	}

	return s
}

// Run принимает запросы до отмены ctx, затем штатно останавливает сервер и возвращается после выхода всех обработчиков.
func (s *Server) Run(ctx context.Context) error {
	stopped := make(chan struct{})

	go func() {
		<-ctx.Done()
		s.log.Info("сервер останавливается, дожидаюсь начатых запросов", zap.String("cause", context.Cause(ctx).Error()))

		shutdownCtx, cancel := context.WithTimeout(context.Background(), s.shutdownTimeout)
		defer cancel()

		if err := s.http.Shutdown(shutdownCtx); err != nil {
			s.log.Warn("запросы не завершились за срок остановки, отменяю их и жду выхода обработчиков", zap.Error(err))
			s.cancelRequests()
			_ = s.http.Close()
		}

		s.handlers.Lock()
		s.cancelRequests()
		close(stopped)
	}()

	s.log.Info("сервер метрик запущен")

	if err := s.http.ListenAndServe(); err != nil && !errors.Is(err, http.ErrServerClosed) {
		return err
	}
	<-stopped

	return nil
}
