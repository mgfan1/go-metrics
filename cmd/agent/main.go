// Агент собирает метрики runtime и системы и отправляет их на сервер батчами.
package main

import (
	"context"
	"crypto/rsa"
	"fmt"
	"os"
	"os/signal"
	"syscall"

	"go.uber.org/zap"

	"github.com/mgfan1/go-metrics/internal/agent"
	"github.com/mgfan1/go-metrics/internal/buildinfo"
	"github.com/mgfan1/go-metrics/internal/config"
	"github.com/mgfan1/go-metrics/internal/crypt"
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
		logger.Error("агент остановлен с ошибкой", zap.Error(err))
		code = 1
	}

	_ = logger.Sync()
	os.Exit(code)
}

func run(logger *zap.Logger) error {
	cfg, err := config.ParseAgent()
	if err != nil {
		return err
	}

	// по gRPC метрики не шифруются, поэтому ключ читается только для HTTP
	var pub *rsa.PublicKey
	if cfg.CryptoKey != "" && cfg.Protocol == config.ProtocolHTTP {
		pub, err = crypt.LoadPublicKey(cfg.CryptoKey)
		if err != nil {
			return err
		}
	}

	a, err := agent.New(cfg, pub, logger.With(zap.String("component", "agent")))
	if err != nil {
		return err
	}

	ctx, stop := signal.NotifyContext(context.Background(), syscall.SIGINT, syscall.SIGTERM, syscall.SIGQUIT)
	defer stop()
	// после первого сигнала перехват снимаем, чтобы второй завершил процесс сразу
	context.AfterFunc(ctx, stop)

	logger.Info("агент запущен", zap.String("protocol", cfg.Protocol))

	a.Run(ctx)

	logger.Info("агент остановлен")
	return nil
}
