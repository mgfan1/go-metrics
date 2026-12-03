package handler

import (
	"crypto/rsa"
	"net/netip"

	"github.com/go-chi/chi/v5"
	"go.uber.org/zap"

	"github.com/mgfan1/go-metrics/internal/middleware"
)

// Router собирает маршруты API с логированием, ограничением размера тела, расшифровкой, gzip и подписью, пустой key отключает подпись, nil priv отключает расшифровку, нулевой subnet снимает ограничение приёма метрик по подсети.
func (h *MetricsHandler) Router(log *zap.Logger, key string, priv *rsa.PrivateKey, subnet netip.Prefix) chi.Router {
	r := chi.NewRouter()
	r.Use(middleware.Logging(log))

	body := chi.Chain(middleware.LimitBody, middleware.Decrypt(priv, log), middleware.Gzip, middleware.HashSign(key), middleware.HashCheck(key, log))

	r.Group(func(r chi.Router) {
		r.Use(body...)

		r.Get("/", h.List)
		r.Get("/ping", h.Ping)

		r.Route("/value", func(r chi.Router) {
			r.Post("/", h.ValueJSON)
			r.Get("/{type}/{name}", h.Value)
		})
	})

	// подсеть проверяется раньше чтения тела, расшифровки и подписи: запрос извне получает 403, и сервер не тратит на него RSA и HMAC
	r.Group(func(r chi.Router) {
		r.Use(middleware.TrustedSubnet(subnet, log))
		r.Use(body...)

		r.Route("/update", func(r chi.Router) {
			r.Post("/", h.UpdateJSON)
			r.Post("/{type}/{name}/{value}", h.Update)
		})

		r.Route("/updates", func(r chi.Router) {
			r.Post("/", h.UpdatesJSON)
		})
	})

	return r
}
