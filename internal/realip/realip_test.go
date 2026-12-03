package realip

import (
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestAllowed(t *testing.T) {
	v4 := netip.MustParsePrefix("192.168.1.0/24")
	v6 := netip.MustParsePrefix("2001:db8::/32")

	cases := []struct {
		name   string
		subnet netip.Prefix
		raw    string
		want   bool
	}{
		{"адрес из подсети", v4, "192.168.1.10", true},
		{"граница подсети", v4, "192.168.1.255", true},
		{"адрес вне подсети", v4, "192.168.2.10", false},
		{"пробелы вокруг адреса", v4, " 192.168.1.10 ", true},
		{"IPv4 в записи IPv6", v4, "::ffff:192.168.1.10", true},
		{"пустой заголовок", v4, "", false},
		{"не адрес", v4, "localhost", false},
		{"адрес с портом", v4, "192.168.1.10:8080", false},
		{"IPv6 из подсети", v6, "2001:db8::1", true},
		{"IPv4 против подсети IPv6", v6, "192.168.1.10", false},
		{"IPv6 с зоной", netip.MustParsePrefix("fe80::/10"), "fe80::1%eth0", true},
		{"нулевая подсеть", netip.Prefix{}, "192.168.1.10", false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, Allowed(c.subnet, c.raw))
		})
	}
}

func TestLocal(t *testing.T) {
	cases := []struct {
		name string
		addr string
	}{
		{"адрес IPv4", "127.0.0.1:9"},
		// в Windows localhost разрешается сначала в ::1, а сервер на localhost слушает 127.0.0.1
		{"имя с адресами IPv4 и IPv6", "localhost:9"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			addr, err := Local(c.addr)
			require.NoError(t, err)
			assert.Equal(t, netip.MustParseAddr("127.0.0.1"), addr)
		})
	}

	_, err := Local("нет такого адреса")
	assert.Error(t, err)
}

func TestLocalIPv6(t *testing.T) {
	addr, err := Local("[::1]:9")
	if err != nil {
		t.Skipf("на хосте нет IPv6: %v", err)
	}
	assert.Equal(t, netip.IPv6Loopback(), addr)
}
