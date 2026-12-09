// Package realip передаёт серверу IP-адрес хоста агента и определяет на сервере, от какого агента пришёл запрос.
package realip

import (
	"context"
	"fmt"
	"net"
	"net/netip"
	"strings"
	"sync/atomic"
)

// Header называет HTTP-заголовок с IP-адресом хоста агента.
const Header = "X-Real-IP"

// MetadataKey называет ключ метаданных gRPC с IP-адресом хоста агента.
const MetadataKey = "x-real-ip"

// Dialer открывает TCP-соединения как net.Dialer и запоминает локальный адрес последнего из них.
type Dialer struct {
	net.Dialer

	local atomic.Pointer[netip.Addr]
}

// DialContext открывает соединение и запоминает его локальный адрес.
func (d *Dialer) DialContext(ctx context.Context, network, address string) (net.Conn, error) {
	conn, err := d.Dialer.DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}

	if local, err := FromAddr(conn.LocalAddr()); err == nil {
		d.local.Store(&local)
	}

	return conn, nil
}

// Addr возвращает локальный адрес последнего соединения, пока соединений не было, нулевой адрес.
func (d *Dialer) Addr() netip.Addr {
	if local := d.local.Load(); local != nil {
		return *local
	}
	return netip.Addr{}
}

// Local возвращает локальный адрес последнего соединения. Пока соединений не было, открывает соединение с address и сразу закрывает его.
func (d *Dialer) Local(ctx context.Context, address string) (netip.Addr, error) {
	if local := d.Addr(); local.IsValid() {
		return local, nil
	}

	conn, err := d.DialContext(ctx, "tcp", address)
	if err != nil {
		return netip.Addr{}, err
	}
	defer conn.Close()

	return FromAddr(conn.LocalAddr())
}

// FromAddr возвращает IP-адрес из адреса соединения без порта и зоны, IPv4 в записи IPv6 переводит в IPv4.
func FromAddr(addr net.Addr) (netip.Addr, error) {
	ap, err := netip.ParseAddrPort(addr.String())
	if err != nil {
		return netip.Addr{}, err
	}

	return ap.Addr().Unmap().WithZone(""), nil
}

// Trust задаёт, от каких агентов сервер принимает метрики.
type Trust struct {
	Subnet netip.Prefix // подсеть агентов, нулевая снимает ограничение
	Proxy  netip.Prefix // подсеть доверенных прокси, нулевая значит, что прокси нет
}

// Agent возвращает адрес агента: адрес пира remote или forwarded, если пир входит в подсеть прокси.
func (t Trust) Agent(remote, forwarded string) (netip.Addr, error) {
	peer, err := netip.ParseAddrPort(remote)
	if err != nil {
		return netip.Addr{}, fmt.Errorf("адрес пира %q: %w", remote, err)
	}

	addr := peer.Addr().Unmap().WithZone("")
	if !t.Proxy.Contains(addr) {
		return addr, nil
	}

	agent, err := netip.ParseAddr(strings.TrimSpace(forwarded))
	if err != nil {
		return netip.Addr{}, fmt.Errorf("прокси %s передал адрес агента %q: %w", addr, forwarded, err)
	}

	return agent.Unmap().WithZone(""), nil
}
