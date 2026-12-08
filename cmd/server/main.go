// Сервер сбора метрик принимает данные агентов по HTTP и gRPC и хранит их в памяти, в JSON-файле или в PostgreSQL.
package main

import (
	"context"
	"crypto/rsa"
	"database/sql"
	"errors"
	"fmt"
	"os"
	"os/signal"
	"syscall"
	"time"

	_ "github.com/jackc/pgx/v5/stdlib"
	"go.uber.org/zap"
	"golang.org/x/sync/errgroup"

	"github.com/mgfan1/go-metrics/internal/audit"
	"github.com/mgfan1/go-metrics/internal/buildinfo"
	"github.com/mgfan1/go-metrics/internal/config"
	"github.com/mgfan1/go-metrics/internal/crypt"
	"github.com/mgfan1/go-metrics/internal/grpcserver"
	"github.com/mgfan1/go-metrics/internal/handler"
	"github.com/mgfan1/go-metrics/internal/realip"
	"github.com/mgfan1/go-metrics/internal/server"
	"github.com/mgfan1/go-metrics/internal/storage"
)

var (
	buildVersion = "N/A"
	buildDate    = "N/A"
	buildCommit  = "N/A"
)

func main() {
	buildinfo.Print(os.Stdout, buildVersion, buildDate, buildCommit)

	logger, err := zap.NewProduction()
	if err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	code := 0
	if err := run(logger); err != nil {
		logger.Error("сервер остановлен с ошибкой", zap.Error(err))
		code = 1
	}

	_ = logger.Sync()
	os.Exit(code)
}

func run(logger *zap.Logger) error {
	cfg, err := config.ParseServer()
	if err != nil {
		return err
	}

	var priv *rsa.PrivateKey
	if cfg.CryptoKey != "" {
		priv, err = crypt.LoadPrivateKey(cfg.CryptoKey)
		if err != nil {
			return err
		}
		logger.Info("зашифрованные запросы расшифровываются приватным ключом", zap.String("file", cfg.CryptoKey))
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT)
	defer stop()
	// после первого сигнала перехват снимаем, чтобы второй завершил процесс сразу
	context.AfterFunc(ctx, stop)

	storeLog := logger.With(zap.String("component", "storage"))

	var db *sql.DB
	var pinger handler.Pinger

	if cfg.DatabaseDSN != "" {
		opened, err := sql.Open("pgx", cfg.DatabaseDSN)
		if err != nil {
			logger.Warn("не открыл соединение с базой", zap.Error(err))
		} else {
			opened.SetMaxOpenConns(10)
			opened.SetMaxIdleConns(10)
			opened.SetConnMaxIdleTime(4 * time.Minute)

			db = opened
			pinger = opened
		}
	}
	defer func() {
		if db != nil {
			db.Close()
		}
	}()

	var repo storage.Repository
	var files *storage.FileStore

	if db != nil {
		pg, err := storage.NewPGStorage(ctx, db, storeLog)
		if err != nil {
			logger.Warn("не подготовил хранилище в базе", zap.Error(err))
		} else {
			repo = pg
			logger.Info("метрики хранятся в базе данных")
		}
	}

	if repo == nil {
		store := storage.NewMemStorage()
		files, err = storage.NewFileStore(store, cfg.FileStorage, cfg.Restore, storeLog)
		if err != nil {
			logger.Warn("не восстановил метрики", zap.Error(err))
		}

		repo = store
		if cfg.StoreInterval <= 0 {
			repo = files.SyncRepository()
		} else {
			go files.RunPeriodic(ctx, cfg.StoreInterval)
		}
	}

	var auditor handler.Auditor
	if cfg.AuditFile != "" || cfg.AuditURL != "" {
		pub, err := newAudit(cfg, logger.With(zap.String("component", "audit")))
		if err != nil {
			return err
		}
		defer func() {
			if err := pub.Close(); err != nil {
				logger.Warn("не закрыл аудит", zap.Error(err))
			}
		}()

		auditor = pub
		logger.Info("аудит включён", zap.String("file", cfg.AuditFile), zap.String("url", cfg.AuditURL))
	}

	trust := realip.Trust{Subnet: cfg.TrustedSubnet, Proxy: cfg.TrustedProxy}
	if trust.Subnet.IsValid() {
		logger.Info("метрики принимаются только из доверенной подсети", zap.Stringer("subnet", trust.Subnet))
		if trust.Proxy.IsValid() {
			logger.Info("адрес агента от доверенного прокси берётся из X-Real-IP и x-real-ip", zap.Stringer("proxy", trust.Proxy))
		}
	} else if trust.Proxy.IsValid() {
		logger.Warn("подсеть прокси задана без доверенной подсети и ни на что не влияет", zap.Stringer("proxy", trust.Proxy))
	}

	metrics := handler.New(repo, pinger, auditor, logger.With(zap.String("component", "handler")))
	router := metrics.Router(logger.With(zap.String("component", "middleware")), cfg.Key, priv, trust)
	srv := server.New(cfg.Addr, router, logger.With(zap.String("component", "server")))

	servers, serversCtx := errgroup.WithContext(ctx)
	servers.Go(func() error { return srv.Run(serversCtx) })

	if cfg.GRPCAddr != "" {
		grpcLog := logger.With(zap.String("component", "grpc"))
		service := grpcserver.NewMetricsService(repo, auditor, grpcLog)
		grpcSrv := grpcserver.New(cfg.GRPCAddr, service, trust, grpcLog)
		servers.Go(func() error { return grpcSrv.Run(serversCtx) })
	}

	err = servers.Wait()

	if files != nil {
		if closeErr := files.Close(); closeErr != nil {
			return errors.Join(err, closeErr)
		}
		logger.Info("метрики сохранены")
	}

	return err
}

func newAudit(cfg config.Server, log *zap.Logger) (*audit.Publisher, error) {
	var observers []audit.Observer

	if cfg.AuditURL != "" {
		remote, err := audit.NewHTTPObserver(cfg.AuditURL, log)
		if err != nil {
			return nil, err
		}
		observers = append(observers, remote)
	}
	if cfg.AuditFile != "" {
		file, err := audit.NewFileObserver(cfg.AuditFile)
		if err != nil {
			return nil, err
		}
		observers = append(observers, file)
	}

	pub := audit.NewPublisher(log)
	for _, o := range observers {
		pub.Register(o)
	}

	return pub, nil
}
