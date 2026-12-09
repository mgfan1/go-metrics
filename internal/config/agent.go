package config

import (
	"errors"
	"flag"
	"fmt"
	"time"
)

// Протоколы, по которым агент отправляет метрики.
const (
	ProtocolHTTP = "http"
	ProtocolGRPC = "grpc"
)

// Agent хранит настройки агента.
type Agent struct {
	Addr           string        // адрес сервера метрик
	ReportInterval time.Duration // период отправки
	PollInterval   time.Duration // период опроса
	Key            string        // ключ подписи отправляемых данных
	RateLimit      int           // предел одновременных запросов к серверу
	CryptoKey      string        // файл с публичным ключом RSA сервера для шифрования
	Protocol       string        // протокол отправки: ProtocolHTTP или ProtocolGRPC
	GRPCAddr       string        // адрес gRPC-сервера метрик
}

// ParseAgent читает настройки агента в том же порядке, что ParseServer, и проверяет периоды, протокол и адрес gRPC.
func ParseAgent() (Agent, error) {
	cfg := Agent{ReportInterval: 10 * time.Second, PollInterval: 2 * time.Second}
	var configPath string

	flag.StringVar(&cfg.Addr, "a", "localhost:8080", "адрес сервера метрик")
	flag.Var(secondsValue{&cfg.ReportInterval}, "r", "`секунд` между отправками метрик")
	flag.Var(secondsValue{&cfg.PollInterval}, "p", "`секунд` между опросами метрик")
	flag.StringVar(&cfg.Key, "k", "", "ключ подписи передаваемых данных")
	flag.IntVar(&cfg.RateLimit, "l", 1, "число одновременных запросов к серверу")
	flag.StringVar(&cfg.CryptoKey, "crypto-key", "", "файл с публичным ключом RSA сервера, без него метрики не шифруются")
	flag.StringVar(&cfg.Protocol, "protocol", ProtocolHTTP, "протокол отправки метрик: http или grpc")
	flag.StringVar(&cfg.GRPCAddr, "grpc-address", "", "адрес gRPC-сервера метрик, нужен для протокола grpc")
	flag.StringVar(&configPath, "c", "", "файл конфигурации в формате JSON")
	flag.StringVar(&configPath, "config", "", "файл конфигурации в формате JSON")
	flag.Parse()

	envString("CONFIG", &configPath)
	if configPath != "" {
		var file agentFile
		if err := readConfig(configPath, &file); err != nil {
			return cfg, err
		}
		file.applyTo(&cfg, explicitFlags())
	}

	envString("ADDRESS", &cfg.Addr)
	envString("KEY", &cfg.Key)
	envString("CRYPTO_KEY", &cfg.CryptoKey)
	envString("PROTOCOL", &cfg.Protocol)
	envString("GRPC_ADDRESS", &cfg.GRPCAddr)

	for _, err := range []error{
		envSeconds("REPORT_INTERVAL", &cfg.ReportInterval),
		envSeconds("POLL_INTERVAL", &cfg.PollInterval),
		envInt("RATE_LIMIT", &cfg.RateLimit),
	} {
		if err != nil {
			return cfg, err
		}
	}

	if cfg.RateLimit <= 0 {
		cfg.RateLimit = 1
	}

	if cfg.ReportInterval <= 0 {
		return cfg, fmt.Errorf("период отправки должен быть больше нуля, получено %s", cfg.ReportInterval)
	}
	if cfg.PollInterval <= 0 {
		return cfg, fmt.Errorf("период опроса должен быть больше нуля, получено %s", cfg.PollInterval)
	}

	switch cfg.Protocol {
	case ProtocolHTTP:
	case ProtocolGRPC:
		if cfg.GRPCAddr == "" {
			return cfg, errors.New("для протокола grpc нужен адрес gRPC-сервера")
		}
	default:
		return cfg, fmt.Errorf("неизвестный протокол %q, ожидается http или grpc", cfg.Protocol)
	}

	return cfg, nil
}

type agentFile struct {
	Address        *string   `json:"address"`
	ReportInterval *duration `json:"report_interval"`
	PollInterval   *duration `json:"poll_interval"`
	Key            *string   `json:"key"`
	RateLimit      *int      `json:"rate_limit"`
	CryptoKey      *string   `json:"crypto_key"`
	Protocol       *string   `json:"protocol"`
	GRPCAddress    *string   `json:"grpc_address"`
}

func (f agentFile) applyTo(cfg *Agent, set map[string]bool) {
	fromFile(set, "a", f.Address, &cfg.Addr)
	fromFile(set, "r", (*time.Duration)(f.ReportInterval), &cfg.ReportInterval)
	fromFile(set, "p", (*time.Duration)(f.PollInterval), &cfg.PollInterval)
	fromFile(set, "k", f.Key, &cfg.Key)
	fromFile(set, "l", f.RateLimit, &cfg.RateLimit)
	fromFile(set, "crypto-key", f.CryptoKey, &cfg.CryptoKey)
	fromFile(set, "protocol", f.Protocol, &cfg.Protocol)
	fromFile(set, "grpc-address", f.GRPCAddress, &cfg.GRPCAddr)
}
