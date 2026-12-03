package handler

import (
	"crypto/rsa"

	"github.com/go-chi/chi/v5"
	"go.uber.org/zap"

	"github.com/mgfan1/go-metrics/internal/middleware"
)

// Router собирает маршруты API с логированием, ограничением размера тела, расшифровкой, gzip и подписью, пустой key отключает подпись, nil priv отключает расшифровку.
func (h *MetricsHandler) Router(log *zap.Logger, key string, priv *rsa.PrivateKey) chi.Router {
	r := chi.NewRouter()

	r.Use(middleware.Logging(log))
	r.Use(middleware.LimitBody)
	r.Use(middleware.Decrypt(priv, log))
	r.Use(middleware.Gzip)
	r.Use(middleware.HashSign(key))
	r.Use(middleware.HashCheck(key, log))

	r.Get("/", h.List)
	r.Get("/ping", h.Ping)

	r.Route("/update", func(r chi.Router) {
		r.Post("/", h.UpdateJSON)
		r.Post("/{type}/{name}/{value}", h.Update)
	})

	r.Route("/updates", func(r chi.Router) {
		r.Post("/", h.UpdatesJSON)
	})

	r.Route("/value", func(r chi.Router) {
		r.Post("/", h.ValueJSON)
		r.Get("/{type}/{name}", h.Value)
	})

	return r
}
