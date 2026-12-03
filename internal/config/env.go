package config

import (
	"encoding"
	"fmt"
	"math"
	"os"
	"strconv"
	"time"
)

// maxSeconds столько секунд ещё помещается в time.Duration, это около 292 лет.
const maxSeconds = math.MaxInt64 / int64(time.Second)

type secondsValue struct {
	d *time.Duration
}

func (s secondsValue) String() string {
	if s.d == nil {
		return "0"
	}
	return strconv.FormatInt(int64(*s.d/time.Second), 10)
}

func (s secondsValue) Set(v string) error {
	d, err := parseSeconds(v)
	if err != nil {
		return err
	}
	*s.d = d
	return nil
}

// parseSeconds разбирает целое число секунд для флагов и переменных окружения. Диапазон проверяется до умножения: число больше maxSeconds при переводе в time.Duration переполнилось бы и превратилось в короткий или отрицательный интервал.
func parseSeconds(v string) (time.Duration, error) {
	n, err := strconv.ParseInt(v, 10, 64)
	if err != nil {
		return 0, err
	}
	if n < 0 || n > maxSeconds {
		return 0, fmt.Errorf("%d сек вне диапазона от 0 до %d", n, maxSeconds)
	}
	return time.Duration(n) * time.Second, nil
}

func envString(name string, dst *string) {
	if v, ok := os.LookupEnv(name); ok {
		*dst = v
	}
}

func envInt(name string, dst *int) error {
	v, ok := os.LookupEnv(name)
	if !ok {
		return nil
	}

	n, err := strconv.Atoi(v)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	*dst = n

	return nil
}

func envSeconds(name string, dst *time.Duration) error {
	v, ok := os.LookupEnv(name)
	if !ok {
		return nil
	}

	if err := (secondsValue{dst}).Set(v); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}

	return nil
}

func envText(name string, dst encoding.TextUnmarshaler) error {
	v, ok := os.LookupEnv(name)
	if !ok {
		return nil
	}

	if err := dst.UnmarshalText([]byte(v)); err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}

	return nil
}

func envBool(name string, dst *bool) error {
	v, ok := os.LookupEnv(name)
	if !ok {
		return nil
	}

	b, err := strconv.ParseBool(v)
	if err != nil {
		return fmt.Errorf("%s: %w", name, err)
	}
	*dst = b

	return nil
}
