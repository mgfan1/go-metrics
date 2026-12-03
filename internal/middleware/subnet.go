package middleware

import (
	"net/http"
	"net/netip"

	"go.uber.org/zap"

	"github.com/mgfan1/go-metrics/internal/realip"
)

// TrustedSubnet пропускает запросы, у которых IP из заголовка X-Real-IP входит в subnet, остальные отклоняет кодом 403, нулевой subnet проверку отключает.
func TrustedSubnet(subnet netip.Prefix, log *zap.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if !subnet.IsValid() {
			return next
		}

		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			ip := r.Header.Get(realip.Header)
			if !realip.Allowed(subnet, ip) {
				log.Warn("запрос не из доверенной подсети", zap.String("ip", ip), zap.String("uri", r.RequestURI))
				http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}
