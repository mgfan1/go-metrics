package config

import (
	"flag"
	"fmt"
	"time"
)

// Server хранит настройки сервера.
type Server struct {
	Addr          string        // адрес и порт сервера
	StoreInterval time.Duration // период сохранения в файл, 0 значит писать сразу
	FileStorage   string        // файл для хранения метрик
	Restore       bool          // загружать метрики из файла при старте
	DatabaseDSN   string        // строка подключения к PostgreSQL
	Key           string        // ключ подписи запросов и ответов
	AuditFile     string        // файл для событий аудита
	AuditURL      string        // адрес приёмника событий аудита
	CryptoKey     string        // файл с приватным ключом RSA для расшифровки запросов
}

// ParseServer читает настройки сервера: значения из файла конфигурации перекрываются флагами, флаги переменными окружения. Отрицательный период сохранения считается ошибкой.
func ParseServer() (Server, error) {
	cfg := Server{StoreInterval: 300 * time.Second}
	var configPath string

	flag.StringVar(&cfg.Addr, "a", "localhost:8080", "адрес и порт запуска сервера")
	flag.Var(secondsValue{&cfg.StoreInterval}, "i", "`секунд` между сохранениями метрик в файл, при значении 0 писать сразу")
	flag.StringVar(&cfg.FileStorage, "f", "/tmp/metrics-db.json", "файл для хранения метрик")
	flag.BoolVar(&cfg.Restore, "r", true, "загружать сохранённые метрики при старте")
	flag.StringVar(&cfg.DatabaseDSN, "d", "", "строка подключения к базе данных")
	flag.StringVar(&cfg.Key, "k", "", "ключ подписи передаваемых данных")
	flag.StringVar(&cfg.AuditFile, "audit-file", "", "файл для событий аудита, без него аудит в файл выключен")
	flag.StringVar(&cfg.AuditURL, "audit-url", "", "адрес приёмника событий аудита, без него отправка выключена")
	flag.StringVar(&cfg.CryptoKey, "crypto-key", "", "файл с приватным ключом RSA, без него запросы не расшифровываются")
	flag.StringVar(&configPath, "c", "", "файл конфигурации в формате JSON")
	flag.StringVar(&configPath, "config", "", "файл конфигурации в формате JSON")
	flag.Parse()

	envString("CONFIG", &configPath)
	if configPath != "" {
		var file serverFile
		if err := readConfig(configPath, &file); err != nil {
			return cfg, err
		}
		file.applyTo(&cfg, explicitFlags())
	}

	envString("ADDRESS", &cfg.Addr)
	// FILE_STORAGE_PATH остался с первых инкрементов для совместимости, STORE_FILE из задания про файл конфигурации важнее
	envString("FILE_STORAGE_PATH", &cfg.FileStorage)
	envString("STORE_FILE", &cfg.FileStorage)
	envString("DATABASE_DSN", &cfg.DatabaseDSN)
	envString("KEY", &cfg.Key)
	envString("AUDIT_FILE", &cfg.AuditFile)
	envString("AUDIT_URL", &cfg.AuditURL)
	envString("CRYPTO_KEY", &cfg.CryptoKey)

	for _, err := range []error{
		envSeconds("STORE_INTERVAL", &cfg.StoreInterval),
		envBool("RESTORE", &cfg.Restore),
	} {
		if err != nil {
			return cfg, err
		}
	}

	// флаги и переменные окружения отрицательное число секунд не пропустят, а длительность из файла может быть "-1s"
	if cfg.StoreInterval < 0 {
		return cfg, fmt.Errorf("период сохранения не может быть отрицательным, получено %s", cfg.StoreInterval)
	}

	return cfg, nil
}

type serverFile struct {
	Address       *string   `json:"address"`
	Restore       *bool     `json:"restore"`
	StoreInterval *duration `json:"store_interval"`
	StoreFile     *string   `json:"store_file"`
	DatabaseDSN   *string   `json:"database_dsn"`
	Key           *string   `json:"key"`
	AuditFile     *string   `json:"audit_file"`
	AuditURL      *string   `json:"audit_url"`
	CryptoKey     *string   `json:"crypto_key"`
}

func (f serverFile) applyTo(cfg *Server, set map[string]bool) {
	fromFile(set, "a", f.Address, &cfg.Addr)
	fromFile(set, "r", f.Restore, &cfg.Restore)
	fromFile(set, "i", (*time.Duration)(f.StoreInterval), &cfg.StoreInterval)
	fromFile(set, "f", f.StoreFile, &cfg.FileStorage)
	fromFile(set, "d", f.DatabaseDSN, &cfg.DatabaseDSN)
	fromFile(set, "k", f.Key, &cfg.Key)
	fromFile(set, "audit-file", f.AuditFile, &cfg.AuditFile)
	fromFile(set, "audit-url", f.AuditURL, &cfg.AuditURL)
	fromFile(set, "crypto-key", f.CryptoKey, &cfg.CryptoKey)
}
