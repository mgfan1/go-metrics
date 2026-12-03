package models

import (
	"math"
	"testing"

	"github.com/stretchr/testify/assert"
)

func TestValidate(t *testing.T) {
	value, delta := 1.5, int64(2)
	nan, inf := math.NaN(), math.Inf(-1)

	cases := []struct {
		name   string
		metric Metrics
		want   error
	}{
		{"gauge", Metrics{ID: "Alloc", MType: Gauge, Value: &value}, nil},
		{"counter", Metrics{ID: "PollCount", MType: Counter, Delta: &delta}, nil},
		{"нет имени", Metrics{MType: Gauge, Value: &value}, ErrNoName},
		{"неизвестный тип", Metrics{ID: "Alloc", MType: "histogram", Value: &value}, ErrUnknownType},
		{"gauge без значения", Metrics{ID: "Alloc", MType: Gauge, Delta: &delta}, ErrNoValue},
		{"counter без значения", Metrics{ID: "PollCount", MType: Counter, Value: &value}, ErrNoValue},
		{"gauge равен NaN", Metrics{ID: "Alloc", MType: Gauge, Value: &nan}, ErrNotFinite},
		{"gauge равен минус бесконечности", Metrics{ID: "Alloc", MType: Gauge, Value: &inf}, ErrNotFinite},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.ErrorIs(t, c.metric.Validate(), c.want)
		})
	}
}
