package config

import (
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func writeConfig(t *testing.T, content string) string {
	t.Helper()

	path := filepath.Join(t.TempDir(), "config.json")
	require.NoError(t, os.WriteFile(path, []byte(content), 0o600))
	return path
}

func TestServerDefaults(t *testing.T) {
	withArgs(t)

	cfg, err := ParseServer()
	require.NoError(t, err)
	assert.Equal(t, Server{
		Addr:          "localhost:8080",
		StoreInterval: 300 * time.Second,
		FileStorage:   "/tmp/metrics-db.json",
		Restore:       true,
	}, cfg)
}

func TestServerConfigFile(t *testing.T) {
	path := writeConfig(t, `{
		"address": "file:8080",
		"restore": false,
		"store_interval": "1s",
		"store_file": "/file/metrics.json",
		"database_dsn": "postgres://file/metrics",
		"crypto_key": "/file/private.pem",
		"key": "ключ из файла",
		"audit_file": "/file/audit.log",
		"audit_url": "http://file/audit",
		"trusted_subnet": "10.0.0.0/8",
		"trusted_proxy": "192.168.1.1/32",
		"grpc_address": "file:3200"
	}`)
	withArgs(t, "-c", path)

	cfg, err := ParseServer()
	require.NoError(t, err)
	assert.Equal(t, Server{
		Addr:          "file:8080",
		StoreInterval: time.Second,
		FileStorage:   "/file/metrics.json",
		Restore:       false,
		DatabaseDSN:   "postgres://file/metrics",
		Key:           "ключ из файла",
		AuditFile:     "/file/audit.log",
		AuditURL:      "http://file/audit",
		CryptoKey:     "/file/private.pem",
		TrustedSubnet: netip.MustParsePrefix("10.0.0.0/8"),
		TrustedProxy:  netip.MustParsePrefix("192.168.1.1/32"),
		GRPCAddr:      "file:3200",
	}, cfg)
}

func TestServerConfigPriority(t *testing.T) {
	path := writeConfig(t, `{"address": "file:8080", "store_interval": "1s", "restore": false, "key": "из файла"}`)

	cases := []struct {
		name string
		args []string
		env  map[string]string
		want Server
	}{
		{
			name: "только файл",
			args: []string{"-c", path},
			want: Server{Addr: "file:8080", StoreInterval: time.Second, FileStorage: "/tmp/metrics-db.json", Key: "из файла"},
		},
		{
			name: "флаг важнее файла",
			args: []string{"-config", path, "-a", "flag:8080", "-i", "5"},
			want: Server{Addr: "flag:8080", StoreInterval: 5 * time.Second, FileStorage: "/tmp/metrics-db.json", Key: "из файла"},
		},
		{
			name: "явный флаг со значением по умолчанию важнее файла",
			args: []string{"-c", path, "-a", "localhost:8080", "-r=true"},
			want: Server{Addr: "localhost:8080", StoreInterval: time.Second, FileStorage: "/tmp/metrics-db.json", Restore: true, Key: "из файла"},
		},
		{
			name: "переменная окружения важнее флага и файла",
			args: []string{"-c", path, "-a", "flag:8080"},
			env:  map[string]string{"ADDRESS": "env:8080", "STORE_INTERVAL": "7", "KEY": "из окружения"},
			want: Server{Addr: "env:8080", StoreInterval: 7 * time.Second, FileStorage: "/tmp/metrics-db.json", Key: "из окружения"},
		},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withArgs(t, c.args...)
			for name, value := range c.env {
				t.Setenv(name, value)
			}

			cfg, err := ParseServer()
			require.NoError(t, err)
			assert.Equal(t, c.want, cfg)
		})
	}
}

func TestServerStoreFileEnv(t *testing.T) {
	path := writeConfig(t, `{"store_file": "/file/metrics.json"}`)

	cases := []struct {
		name string
		env  map[string]string
		want string
	}{
		{"без переменных флаг важнее файла", nil, "/flag/metrics.json"},
		{"STORE_FILE важнее флага и файла", map[string]string{"STORE_FILE": "/env/store.json"}, "/env/store.json"},
		{"прежнее имя FILE_STORAGE_PATH тоже работает", map[string]string{"FILE_STORAGE_PATH": "/env/legacy.json"}, "/env/legacy.json"},
		{"STORE_FILE важнее FILE_STORAGE_PATH", map[string]string{"STORE_FILE": "/env/store.json", "FILE_STORAGE_PATH": "/env/legacy.json"}, "/env/store.json"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withArgs(t, "-c", path, "-f", "/flag/metrics.json")
			for name, value := range c.env {
				t.Setenv(name, value)
			}

			cfg, err := ParseServer()
			require.NoError(t, err)
			assert.Equal(t, c.want, cfg.FileStorage)
		})
	}
}

func TestServerRejectsNegativeStoreIntervalFromFile(t *testing.T) {
	withArgs(t, "-c", writeConfig(t, `{"store_interval": "-1s"}`))

	_, err := ParseServer()
	assert.ErrorContains(t, err, "период сохранения")
}

func TestServerFlagsBeatConfigFile(t *testing.T) {
	path := writeConfig(t, `{"trusted_subnet": "10.0.0.0/8", "grpc_address": "file:3200"}`)
	withArgs(t, "-c", path, "-t", "192.168.0.0/16", "-grpc-address", "flag:3200")

	cfg, err := ParseServer()
	require.NoError(t, err)
	assert.Equal(t, netip.MustParsePrefix("192.168.0.0/16"), cfg.TrustedSubnet)
	assert.Equal(t, "flag:3200", cfg.GRPCAddr)
}

func TestConfigPathFromEnvBeatsFlag(t *testing.T) {
	fromFlag := writeConfig(t, `{"address": "flag-file:8080"}`)
	fromEnv := writeConfig(t, `{"address": "env-file:8080"}`)
	withArgs(t, "-c", fromFlag)
	t.Setenv("CONFIG", fromEnv)

	cfg, err := ParseServer()
	require.NoError(t, err)
	assert.Equal(t, "env-file:8080", cfg.Addr)
}

func TestServerConfigFileErrors(t *testing.T) {
	cases := []struct {
		name string
		path string
	}{
		{"файла нет", filepath.Join(t.TempDir(), "нет.json")},
		{"не JSON", writeConfig(t, `address: file:8080`)},
		{"комментарий в JSON", writeConfig(t, "{\"address\": \"file:8080\" // адрес\n}")},
		{"длительность без единицы", writeConfig(t, `{"store_interval": "10"}`)},
		{"длительность числом", writeConfig(t, `{"store_interval": 10}`)},
		{"строка вместо bool", writeConfig(t, `{"restore": "да"}`)},
		{"подсеть без длины префикса", writeConfig(t, `{"trusted_subnet": "10.0.0.0"}`)},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withArgs(t, "-c", c.path)

			_, err := ParseServer()
			assert.ErrorContains(t, err, "файл конфигурации")
		})
	}
}

func TestAgentConfigFile(t *testing.T) {
	path := writeConfig(t, `{
		"address": "file:8080",
		"report_interval": "500ms",
		"poll_interval": "250ms",
		"crypto_key": "/file/public.pem",
		"key": "ключ из файла",
		"rate_limit": 4,
		"protocol": "grpc",
		"grpc_address": "file:3200"
	}`)
	withArgs(t, "-config", path)

	cfg, err := ParseAgent()
	require.NoError(t, err)
	assert.Equal(t, Agent{
		Addr:           "file:8080",
		ReportInterval: 500 * time.Millisecond,
		PollInterval:   250 * time.Millisecond,
		Key:            "ключ из файла",
		RateLimit:      4,
		CryptoKey:      "/file/public.pem",
		Protocol:       ProtocolGRPC,
		GRPCAddr:       "file:3200",
	}, cfg)
}

func TestAgentFlagsAndEnvBeatConfigFile(t *testing.T) {
	path := writeConfig(t, `{"report_interval": "30s", "poll_interval": "5s", "rate_limit": 4, "key": "из файла"}`)
	withArgs(t, "-c", path, "-r", "20", "-l", "2")
	t.Setenv("POLL_INTERVAL", "3")

	cfg, err := ParseAgent()
	require.NoError(t, err)
	assert.Equal(t, 20*time.Second, cfg.ReportInterval)
	assert.Equal(t, 3*time.Second, cfg.PollInterval)
	assert.Equal(t, 2, cfg.RateLimit)
	assert.Equal(t, "из файла", cfg.Key)
}

func TestAgentProtocolFlagsBeatConfigFile(t *testing.T) {
	path := writeConfig(t, `{"protocol": "grpc", "grpc_address": "file:3200"}`)
	withArgs(t, "-c", path, "-protocol", "http", "-grpc-address", "flag:3200")

	cfg, err := ParseAgent()
	require.NoError(t, err)
	assert.Equal(t, ProtocolHTTP, cfg.Protocol)
	assert.Equal(t, "flag:3200", cfg.GRPCAddr)
}

func TestAgentConfigFileErrors(t *testing.T) {
	cases := []struct {
		name    string
		content string
	}{
		{"нулевой период отправки", `{"report_interval": "0s"}`},
		{"отрицательный период опроса", `{"poll_interval": "-1s"}`},
		{"длительность словами", `{"report_interval": "раз в секунду"}`},
		{"неизвестный протокол", `{"protocol": "udp"}`},
		{"grpc без адреса", `{"protocol": "grpc"}`},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withArgs(t, "-c", writeConfig(t, c.content))

			_, err := ParseAgent()
			assert.Error(t, err)
		})
	}
}
