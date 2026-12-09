package handler

import (
	"encoding/json"
	"fmt"
	"net/http"

	"go.uber.org/zap"

	"github.com/mgfan1/go-metrics/internal/idempotency"
	"github.com/mgfan1/go-metrics/internal/middleware"
	models "github.com/mgfan1/go-metrics/internal/model"
)

// UpdateJSON обрабатывает POST /update/ с метрикой в JSON и возвращает её новое значение.
func (h *MetricsHandler) UpdateJSON(w http.ResponseWriter, r *http.Request) {
	var m models.Metrics
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		middleware.BadBody(w, err, "некорректный JSON")
		return
	}
	if err := m.Validate(); err != nil {
		h.invalid(w, err)
		return
	}

	switch m.MType {
	case models.Gauge:
		if err := h.store.UpdateGauge(r.Context(), m.ID, *m.Value); err != nil {
			h.storeFailed(w, err)
			return
		}
		m.Delta = nil
	case models.Counter:
		if err := h.store.AddCounter(r.Context(), m.ID, *m.Delta); err != nil {
			h.storeFailed(w, err)
			return
		}
		total, err := h.store.Counter(r.Context(), m.ID)
		if err != nil {
			h.readFailed(w, r, err)
			return
		}
		m.Delta = &total
		m.Value = nil
	}

	h.audit(r, m)
	h.writeJSON(w, m)
}

// UpdatesJSON обрабатывает POST /updates/ с батчем метрик, при ошибке в любой метрике батч не применяется.
func (h *MetricsHandler) UpdatesJSON(w http.ResponseWriter, r *http.Request) {
	key := r.Header.Get(idempotency.Header)
	if len(key) > idempotency.MaxLen {
		http.Error(w, fmt.Sprintf("ключ батча длиннее %d символов", idempotency.MaxLen), http.StatusBadRequest)
		return
	}

	var metrics []models.Metrics
	if err := json.NewDecoder(r.Body).Decode(&metrics); err != nil {
		middleware.BadBody(w, err, "некорректный JSON")
		return
	}
	if metrics == nil {
		metrics = []models.Metrics{}
	}

	for _, m := range metrics {
		if err := m.Validate(); err != nil {
			h.invalid(w, err)
			return
		}
	}

	applied, err := h.store.UpdateBatch(r.Context(), key, metrics)
	if err != nil {
		h.storeFailed(w, err)
		return
	}

	if applied {
		h.audit(r, metrics...)
	} else {
		h.log.Info("батч с этим ключом уже применён, повтор пропущен", zap.String("key", key))
	}
	h.writeJSON(w, metrics)
}

// ValueJSON обрабатывает POST /value/ и возвращает метрику с текущим значением.
func (h *MetricsHandler) ValueJSON(w http.ResponseWriter, r *http.Request) {
	var m models.Metrics
	if err := json.NewDecoder(r.Body).Decode(&m); err != nil {
		middleware.BadBody(w, err, "некорректный JSON")
		return
	}

	switch m.MType {
	case models.Gauge:
		v, err := h.store.Gauge(r.Context(), m.ID)
		if err != nil {
			h.readFailed(w, r, err)
			return
		}
		m.Value = &v
		m.Delta = nil
	case models.Counter:
		v, err := h.store.Counter(r.Context(), m.ID)
		if err != nil {
			h.readFailed(w, r, err)
			return
		}
		m.Delta = &v
		m.Value = nil
	default:
		http.Error(w, "неизвестный тип метрики", http.StatusBadRequest)
		return
	}

	h.writeJSON(w, m)
}

func (h *MetricsHandler) writeJSON(w http.ResponseWriter, body any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusOK)

	if err := json.NewEncoder(w).Encode(body); err != nil {
		h.log.Warn("не отправил ответ", zap.Error(err))
	}
}
