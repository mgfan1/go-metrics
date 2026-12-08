package config

import (
	"flag"
	"io"
	"net/netip"
	"os"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func withArgs(t *testing.T, args ...string) {
	t.Helper()

	for _, name := range []string{"ADDRESS", "REPORT_INTERVAL", "POLL_INTERVAL", "KEY", "RATE_LIMIT", "STORE_INTERVAL", "FILE_STORAGE_PATH", "STORE_FILE", "RESTORE", "DATABASE_DSN", "AUDIT_FILE", "AUDIT_URL", "CRYPTO_KEY", "TRUSTED_SUBNET", "TRUSTED_PROXY", "GRPC_ADDRESS", "PROTOCOL", "CONFIG"} {
		t.Setenv(name, "")
		require.NoError(t, os.Unsetenv(name))
	}

	oldArgs, oldFlags := os.Args, flag.CommandLine
	t.Cleanup(func() {
		os.Args, flag.CommandLine = oldArgs, oldFlags
	})

	os.Args = append([]string{"app"}, args...)
	flag.CommandLine = flag.NewFlagSet(os.Args[0], flag.ContinueOnError)
}

func TestServerKeyFromFlag(t *testing.T) {
	withArgs(t, "-k", "ключ из флага")

	cfg, err := ParseServer()
	require.NoError(t, err)
	assert.Equal(t, "ключ из флага", cfg.Key)
}

func TestServerEnvBeatsFlag(t *testing.T) {
	withArgs(t, "-a", ":9090", "-k", "invalidkey")
	t.Setenv("ADDRESS", "localhost:8081")
	t.Setenv("KEY", "настоящий ключ")

	cfg, err := ParseServer()
	require.NoError(t, err)
	assert.Equal(t, "настоящий ключ", cfg.Key)
	assert.Equal(t, "localhost:8081", cfg.Addr)
}

func TestServerAuditOffByDefault(t *testing.T) {
	withArgs(t)

	cfg, err := ParseServer()
	require.NoError(t, err)
	assert.Empty(t, cfg.AuditFile)
	assert.Empty(t, cfg.AuditURL)
}

func TestServerAuditFromFlags(t *testing.T) {
	withArgs(t, "--audit-file", "/tmp/audit.log", "--audit-url", "http://localhost:9000/audit")

	cfg, err := ParseServer()
	require.NoError(t, err)
	assert.Equal(t, "/tmp/audit.log", cfg.AuditFile)
	assert.Equal(t, "http://localhost:9000/audit", cfg.AuditURL)
}

func TestServerAuditEnvBeatsFlags(t *testing.T) {
	withArgs(t, "--audit-file", "/tmp/flag.log", "--audit-url", "http://flag/audit")
	t.Setenv("AUDIT_FILE", "/var/log/audit.log")
	t.Setenv("AUDIT_URL", "http://audit.local/events")

	cfg, err := ParseServer()
	require.NoError(t, err)
	assert.Equal(t, "/var/log/audit.log", cfg.AuditFile)
	assert.Equal(t, "http://audit.local/events", cfg.AuditURL)
}

func TestServerCryptoKeyFromFlag(t *testing.T) {
	withArgs(t, "-crypto-key", "/keys/private.pem")

	cfg, err := ParseServer()
	require.NoError(t, err)
	assert.Equal(t, "/keys/private.pem", cfg.CryptoKey)
}

func TestServerCryptoKeyEnvBeatsFlag(t *testing.T) {
	withArgs(t, "-crypto-key", "/flag/private.pem")
	t.Setenv("CRYPTO_KEY", "/env/private.pem")

	cfg, err := ParseServer()
	require.NoError(t, err)
	assert.Equal(t, "/env/private.pem", cfg.CryptoKey)
}

func TestServerTrustedSubnet(t *testing.T) {
	cases := []struct {
		name string
		args []string
		env  map[string]string
		want netip.Prefix
	}{
		{"по умолчанию выключена", nil, nil, netip.Prefix{}},
		{"из флага", []string{"-t", "192.168.0.0/16"}, nil, netip.MustParsePrefix("192.168.0.0/16")},
		{"переменная окружения важнее флага", []string{"-t", "192.168.0.0/16"}, map[string]string{"TRUSTED_SUBNET": "10.0.0.0/8"}, netip.MustParsePrefix("10.0.0.0/8")},
		{"пустая переменная окружения выключает", []string{"-t", "192.168.0.0/16"}, map[string]string{"TRUSTED_SUBNET": ""}, netip.Prefix{}},
		{"IPv6", []string{"-t", "2001:db8::/32"}, nil, netip.MustParsePrefix("2001:db8::/32")},
		{"биты хоста обнуляются", []string{"-t", "10.1.2.3/8"}, nil, netip.MustParsePrefix("10.0.0.0/8")},
		{"подсеть IPv4 в записи IPv6", []string{"-t", "::ffff:10.0.0.0/104"}, nil, netip.MustParsePrefix("10.0.0.0/8")},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withArgs(t, c.args...)
			for name, value := range c.env {
				t.Setenv(name, value)
			}

			cfg, err := ParseServer()
			require.NoError(t, err)
			assert.Equal(t, c.want, cfg.TrustedSubnet)
		})
	}
}

func TestServerBadTrustedSubnet(t *testing.T) {
	withArgs(t)
	t.Setenv("TRUSTED_SUBNET", "10.0.0.0/33")

	_, err := ParseServer()
	require.Error(t, err)
	assert.ErrorContains(t, err, "TRUSTED_SUBNET")
}

func TestServerTrustedProxy(t *testing.T) {
	cases := []struct {
		name string
		args []string
		env  map[string]string
		want netip.Prefix
	}{
		{"по умолчанию прокси нет", nil, nil, netip.Prefix{}},
		{"из флага", []string{"-trusted-proxy", "192.168.0.0/16"}, nil, netip.MustParsePrefix("192.168.0.0/16")},
		{"переменная окружения важнее флага", []string{"-trusted-proxy", "192.168.0.0/16"}, map[string]string{"TRUSTED_PROXY": "10.0.0.1/32"}, netip.MustParsePrefix("10.0.0.1/32")},
		{"подсеть IPv4 в записи IPv6", []string{"-trusted-proxy", "::ffff:10.0.0.0/104"}, nil, netip.MustParsePrefix("10.0.0.0/8")},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withArgs(t, c.args...)
			for name, value := range c.env {
				t.Setenv(name, value)
			}

			cfg, err := ParseServer()
			require.NoError(t, err)
			assert.Equal(t, c.want, cfg.TrustedProxy)
		})
	}

	withArgs(t)
	t.Setenv("TRUSTED_PROXY", "прокси")
	_, err := ParseServer()
	assert.ErrorContains(t, err, "TRUSTED_PROXY")
}

func TestServerBadStoreInterval(t *testing.T) {
	withArgs(t)
	t.Setenv("STORE_INTERVAL", "не число")

	_, err := ParseServer()
	require.Error(t, err)
	assert.ErrorContains(t, err, "STORE_INTERVAL")
}

func TestParseSeconds(t *testing.T) {
	cases := []struct {
		in      string
		want    time.Duration
		wantErr bool
	}{
		{in: "0", want: 0},
		{in: "300", want: 300 * time.Second},
		{in: "9223372036", want: 9223372036 * time.Second},
		{in: "9223372037", wantErr: true},
		{in: "18446744074", wantErr: true}, // без проверки умножение дало бы 290 мс
		{in: "99999999999999999999", wantErr: true},
		{in: "-1", wantErr: true},
		{in: "5s", wantErr: true},
	}

	for _, c := range cases {
		t.Run(c.in, func(t *testing.T) {
			got, err := parseSeconds(c.in)
			if c.wantErr {
				assert.Error(t, err)
				return
			}
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}
}

func TestSecondsOutOfRangeRejectedByFlagAndEnv(t *testing.T) {
	const tooLong = "9223372037"

	t.Run("флаг", func(t *testing.T) {
		d := 300 * time.Second
		flags := flag.NewFlagSet("server", flag.ContinueOnError)
		flags.SetOutput(io.Discard)
		flags.Var(secondsValue{&d}, "i", "")

		assert.Error(t, flags.Parse([]string{"-i", tooLong}))
		assert.Equal(t, 300*time.Second, d, "отклонённый флаг не должен менять значение")
	})

	cases := []struct {
		env   string
		parse func() error
	}{
		{"STORE_INTERVAL", func() error { _, err := ParseServer(); return err }},
		{"REPORT_INTERVAL", func() error { _, err := ParseAgent(); return err }},
		{"POLL_INTERVAL", func() error { _, err := ParseAgent(); return err }},
	}

	for _, c := range cases {
		t.Run(c.env, func(t *testing.T) {
			withArgs(t)
			t.Setenv(c.env, tooLong)

			assert.ErrorContains(t, c.parse(), c.env)
		})
	}
}

func TestServerBadRestore(t *testing.T) {
	withArgs(t)
	t.Setenv("RESTORE", "maybe")

	_, err := ParseServer()
	require.Error(t, err)
	assert.ErrorContains(t, err, "RESTORE")
}

func TestAgentKeyFromFlag(t *testing.T) {
	withArgs(t, "-k", "ключ из флага")

	cfg, err := ParseAgent()
	require.NoError(t, err)
	assert.Equal(t, "ключ из флага", cfg.Key)
}

func TestAgentEnvBeatsFlag(t *testing.T) {
	withArgs(t, "-k", "invalidkey", "-r", "30")
	t.Setenv("KEY", "настоящий ключ")
	t.Setenv("REPORT_INTERVAL", "5")

	cfg, err := ParseAgent()
	require.NoError(t, err)
	assert.Equal(t, "настоящий ключ", cfg.Key)
	assert.Equal(t, 5*time.Second, cfg.ReportInterval)
}

func TestAgentRateLimitFromFlag(t *testing.T) {
	withArgs(t, "-l", "7")

	cfg, err := ParseAgent()
	require.NoError(t, err)
	assert.Equal(t, 7, cfg.RateLimit)
}

func TestAgentRateLimitEnvBeatsFlag(t *testing.T) {
	withArgs(t, "-l", "7")
	t.Setenv("RATE_LIMIT", "3")

	cfg, err := ParseAgent()
	require.NoError(t, err)
	assert.Equal(t, 3, cfg.RateLimit)
}

func TestAgentRateLimitFallsBackToOne(t *testing.T) {
	withArgs(t, "-l", "0")

	cfg, err := ParseAgent()
	require.NoError(t, err)
	assert.Equal(t, 1, cfg.RateLimit)
}

func TestAgentBadRateLimit(t *testing.T) {
	withArgs(t)
	t.Setenv("RATE_LIMIT", "не число")

	_, err := ParseAgent()
	require.Error(t, err)
	assert.ErrorContains(t, err, "RATE_LIMIT")
}

func TestAgentCryptoKeyFromFlag(t *testing.T) {
	withArgs(t, "-crypto-key", "/keys/public.pem")

	cfg, err := ParseAgent()
	require.NoError(t, err)
	assert.Equal(t, "/keys/public.pem", cfg.CryptoKey)
}

func TestAgentCryptoKeyEnvBeatsFlag(t *testing.T) {
	withArgs(t, "-crypto-key", "/flag/public.pem")
	t.Setenv("CRYPTO_KEY", "/env/public.pem")

	cfg, err := ParseAgent()
	require.NoError(t, err)
	assert.Equal(t, "/env/public.pem", cfg.CryptoKey)
}

func TestAgentRejectsNonPositiveIntervals(t *testing.T) {
	withArgs(t, "-p", "0")

	_, err := ParseAgent()
	require.Error(t, err)
}

func TestAgentProtocol(t *testing.T) {
	cases := []struct {
		name     string
		args     []string
		env      map[string]string
		protocol string
		grpcAddr string
	}{
		{"по умолчанию HTTP", nil, nil, ProtocolHTTP, ""},
		{"gRPC из флагов", []string{"-protocol", "grpc", "-grpc-address", "localhost:3200"}, nil, ProtocolGRPC, "localhost:3200"},
		{"переменные окружения важнее флагов", []string{"-protocol", "http", "-grpc-address", "flag:3200"}, map[string]string{"PROTOCOL": "grpc", "GRPC_ADDRESS": "env:3200"}, ProtocolGRPC, "env:3200"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withArgs(t, c.args...)
			for name, value := range c.env {
				t.Setenv(name, value)
			}

			cfg, err := ParseAgent()
			require.NoError(t, err)
			assert.Equal(t, c.protocol, cfg.Protocol)
			assert.Equal(t, c.grpcAddr, cfg.GRPCAddr)
		})
	}
}

func TestAgentBadProtocol(t *testing.T) {
	cases := []struct {
		name string
		args []string
	}{
		{"неизвестный протокол", []string{"-protocol", "udp"}},
		{"gRPC без адреса", []string{"-protocol", "grpc"}},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			withArgs(t, c.args...)

			_, err := ParseAgent()
			assert.Error(t, err)
		})
	}
}

func TestServerGRPCAddress(t *testing.T) {
	withArgs(t, "-grpc-address", ":3200")
	t.Setenv("GRPC_ADDRESS", "localhost:3300")

	cfg, err := ParseServer()
	require.NoError(t, err)
	assert.Equal(t, "localhost:3300", cfg.GRPCAddr)
}
