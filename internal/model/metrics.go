// Package models описывает метрики, которыми обмениваются агент и сервер.
package models

import (
	"errors"
	"math"
)

// Типы метрик для поля MType.
const (
	Counter = "counter" // значения складываются
	Gauge   = "gauge"   // хранится последнее значение
)

// Ошибки проверки метрики.
var (
	ErrNoName      = errors.New("не задано имя метрики")
	ErrUnknownType = errors.New("неизвестный тип метрики")
	ErrNoValue     = errors.New("не задано значение метрики")
	ErrNotFinite   = errors.New("значение gauge должно быть конечным числом")
)

// Metrics описывает метрику в запросах и ответах сервера.
//
// NOTE: Не усложняем пример, вводя иерархическую вложенность структур.
// Органичиваясь плоской моделью.
// Delta и Value объявлены через указатели,
// что бы отличать значение "0", от не заданного значения
// и соответственно не кодировать в структуру.
type Metrics struct {
	ID    string   `json:"id"`              // имя метрики
	MType string   `json:"type"`            // тип: gauge или counter
	Delta *int64   `json:"delta,omitempty"` // значение counter
	Value *float64 `json:"value,omitempty"` // значение gauge
	Hash  string   `json:"hash,omitempty"`  // не используется, подпись передаётся в заголовке HashSHA256
}

// Validate проверяет, что у метрики есть имя, известный тип и значение этого типа.
// NaN и бесконечность в gauge тоже ошибка: их не записать в JSON, и сервер перестал бы сохранять файл с метриками.
func (m Metrics) Validate() error {
	if m.ID == "" {
		return ErrNoName
	}

	switch m.MType {
	case Gauge:
		if m.Value == nil {
			return ErrNoValue
		}
		if math.IsNaN(*m.Value) || math.IsInf(*m.Value, 0) {
			return ErrNotFinite
		}
	case Counter:
		if m.Delta == nil {
			return ErrNoValue
		}
	default:
		return ErrUnknownType
	}

	return nil
}
