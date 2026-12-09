package realip

import (
	"net"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestTrustAgent(t *testing.T) {
	proxy := netip.MustParsePrefix("10.0.0.0/8")

	cases := []struct {
		name      string
		trust     Trust
		remote    string
		forwarded string
		want      string
	}{
		{"без прокси адрес берётся из соединения", Trust{}, "192.168.1.10:5000", "10.1.2.3", "192.168.1.10"},
		{"заголовок от пира вне подсети прокси не учитывается", Trust{Proxy: proxy}, "192.168.1.10:5000", "10.1.2.3", "192.168.1.10"},
		{"адрес агента от прокси", Trust{Proxy: proxy}, "10.0.0.5:5000", "192.168.1.10", "192.168.1.10"},
		{"пробелы вокруг адреса от прокси", Trust{Proxy: proxy}, "10.0.0.5:5000", " 192.168.1.10 ", "192.168.1.10"},
		{"IPv4 в записи IPv6 от прокси", Trust{Proxy: proxy}, "10.0.0.5:5000", "::ffff:192.168.1.10", "192.168.1.10"},
		{"пир IPv4 в записи IPv6", Trust{}, "[::ffff:192.168.1.10]:5000", "", "192.168.1.10"},
		{"пир IPv6", Trust{}, "[::1]:5000", "", "::1"},
		{"пир IPv6 с зоной", Trust{}, "[fe80::1%eth0]:5000", "", "fe80::1"},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := c.trust.Agent(c.remote, c.forwarded)
			require.NoError(t, err)
			assert.Equal(t, netip.MustParseAddr(c.want), got)
		})
	}
}

func TestTrustAgentErrors(t *testing.T) {
	proxy := Trust{Proxy: netip.MustParsePrefix("10.0.0.0/8")}

	cases := []struct {
		name      string
		remote    string
		forwarded string
	}{
		{"прокси не передал адрес", "10.0.0.5:5000", ""},
		{"прокси передал не адрес", "10.0.0.5:5000", "localhost"},
		{"прокси передал адрес с портом", "10.0.0.5:5000", "192.168.1.10:8080"},
		{"неразборчивый адрес пира", "pipe", ""},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			_, err := proxy.Agent(c.remote, c.forwarded)
			assert.Error(t, err)
		})
	}
}

func TestFromAddr(t *testing.T) {
	cases := []struct {
		name string
		addr net.Addr
		want netip.Addr
	}{
		{"IPv4", &net.TCPAddr{IP: net.IPv4(127, 0, 0, 1), Port: 8080}, netip.MustParseAddr("127.0.0.1")},
		{"IPv6", &net.TCPAddr{IP: net.IPv6loopback, Port: 8080}, netip.IPv6Loopback()},
		{"IPv6 с зоной", &net.TCPAddr{IP: net.ParseIP("fe80::1"), Port: 8080, Zone: "eth0"}, netip.MustParseAddr("fe80::1")},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			got, err := FromAddr(c.addr)
			require.NoError(t, err)
			assert.Equal(t, c.want, got)
		})
	}

	_, err := FromAddr(&net.UnixAddr{Name: "metrics.sock", Net: "unix"})
	assert.Error(t, err)
}

func TestDialerRemembersLocalAddr(t *testing.T) {
	lis, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	defer lis.Close()

	var d Dialer
	conn, err := d.DialContext(t.Context(), "tcp", lis.Addr().String())
	require.NoError(t, err)
	defer conn.Close()

	local, err := d.Local(t.Context(), "")
	require.NoError(t, err)
	assert.Equal(t, netip.MustParseAddr("127.0.0.1"), local)
}

func TestDialerLocalFailsWithoutServer(t *testing.T) {
	lis, err := net.Listen("tcp4", "127.0.0.1:0")
	require.NoError(t, err)
	addr := lis.Addr().String()
	require.NoError(t, lis.Close())

	var d Dialer
	_, err = d.Local(t.Context(), addr)
	assert.Error(t, err)
}

func TestDialerLocalTakesFamilyServerAccepts(t *testing.T) {
	requireDualStackLocalhost(t)

	cases := []struct {
		name    string
		network string
		listen  string
		want    netip.Addr
	}{
		{"сервер только на IPv6", "tcp6", "[::1]:0", netip.IPv6Loopback()},
		{"сервер только на IPv4", "tcp4", "127.0.0.1:0", netip.MustParseAddr("127.0.0.1")},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			lis, err := net.Listen(c.network, c.listen)
			if err != nil {
				t.Skipf("не слушается %s: %v", c.listen, err)
			}
			defer lis.Close()

			_, port, err := net.SplitHostPort(lis.Addr().String())
			require.NoError(t, err)

			var d Dialer
			local, err := d.Local(t.Context(), net.JoinHostPort("localhost", port))
			require.NoError(t, err)
			assert.Equal(t, c.want, local)
		})
	}
}

func requireDualStackLocalhost(t *testing.T) {
	t.Helper()

	addrs, err := net.DefaultResolver.LookupNetIP(t.Context(), "ip", "localhost")
	if err != nil {
		t.Skipf("localhost не разрешается: %v", err)
	}

	var v4, v6 bool
	for _, a := range addrs {
		if a.Unmap().Is4() {
			v4 = true
		} else {
			v6 = true
		}
	}
	if !v4 || !v6 {
		t.Skipf("localhost разрешается в %v, а нужны адреса обоих семейств", addrs)
	}
}
