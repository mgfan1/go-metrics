package handler

import (
	"crypto/rsa"

	"github.com/go-chi/chi/v5"
	"go.uber.org/zap"

	"github.com/mgfan1/go-metrics/internal/middleware"
	"github.com/mgfan1/go-metrics/internal/realip"
)

// Router собирает маршруты API с логированием, ограничением размера тела, расшифровкой, gzip и подписью, пустой key отключает подпись, nil priv отключает расшифровку, нулевая trust.Subnet отключает проверку подсети.
func (h *MetricsHandler) Router(log *zap.Logger, key string, priv *rsa.PrivateKey, trust realip.Trust) chi.Router {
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

	r.Group(func(r chi.Router) {
		r.Use(middleware.TrustedSubnet(trust, log))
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
