package middleware

import (
	"net/http"

	"go.uber.org/zap"

	"github.com/mgfan1/go-metrics/internal/realip"
)

// TrustedSubnet пропускает запросы агентов из подсети trust.Subnet, остальные отклоняет кодом 403, нулевая подсеть проверку отключает.
func TrustedSubnet(trust realip.Trust, log *zap.Logger) func(http.Handler) http.Handler {
	return func(next http.Handler) http.Handler {
		if !trust.Subnet.IsValid() {
			return next
		}

		return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			forwarded := r.Header.Get(realip.Header)

			agent, err := trust.Agent(r.RemoteAddr, forwarded)
			if err != nil || !trust.Subnet.Contains(agent) {
				log.Warn("запрос не из доверенной подсети",
					zap.String("remote", r.RemoteAddr),
					zap.String("x_real_ip", forwarded),
					zap.String("uri", r.RequestURI),
					zap.Error(err),
				)
				http.Error(w, http.StatusText(http.StatusForbidden), http.StatusForbidden)
				return
			}

			next.ServeHTTP(w, r)
		})
	}
}
