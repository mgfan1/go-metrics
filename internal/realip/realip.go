// Package realip передаёт серверу IP-адрес хоста агента и проверяет его по доверенной подсети.
package realip

import (
	"net"
	"net/netip"
	"strings"
)

// Header называет HTTP-заголовок с IP-адресом хоста агента.
const Header = "X-Real-IP"

// MetadataKey называет ключ метаданных gRPC с IP-адресом хоста агента.
const MetadataKey = "x-real-ip"

// Local возвращает IP-адрес, с которого хост отправляет пакеты на addr, сами пакеты при этом не уходят.
// Если имя хоста разрешается и в IPv4, и в IPv6, как localhost, берётся IPv4: сервер, запущенный на таком имени, слушает IPv4.
func Local(addr string) (netip.Addr, error) {
	conn, err := net.Dial("udp4", addr)
	if err != nil {
		conn, err = net.Dial("udp", addr)
	}
	if err != nil {
		return netip.Addr{}, err
	}
	defer conn.Close()

	local, err := netip.ParseAddrPort(conn.LocalAddr().String())
	if err != nil {
		return netip.Addr{}, err
	}

	return local.Addr().Unmap().WithZone(""), nil
}

// Allowed сообщает, входит ли IP-адрес из строки raw в подсеть subnet.
func Allowed(subnet netip.Prefix, raw string) bool {
	addr, err := netip.ParseAddr(strings.TrimSpace(raw))
	if err != nil {
		return false
	}

	// адрес с зоной вроде fe80::1%eth0 Contains не пропускает никогда
	return subnet.Contains(addr.Unmap().WithZone(""))
}
