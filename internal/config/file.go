package config

import (
	"encoding/json"
	"flag"
	"fmt"
	"os"
	"time"
)

type duration time.Duration

func (d *duration) UnmarshalJSON(b []byte) error {
	var s string
	if err := json.Unmarshal(b, &s); err != nil {
		return err
	}

	v, err := time.ParseDuration(s)
	if err != nil {
		return err
	}
	*d = duration(v)

	return nil
}

func readConfig(path string, dst any) error {
	data, err := os.ReadFile(path)
	if err != nil {
		return fmt.Errorf("файл конфигурации: %w", err)
	}

	if err := json.Unmarshal(data, dst); err != nil {
		return fmt.Errorf("файл конфигурации %s: %w", path, err)
	}
	return nil
}

func explicitFlags() map[string]bool {
	set := make(map[string]bool)
	flag.Visit(func(f *flag.Flag) { set[f.Name] = true })
	return set
}

func fromFile[T any](set map[string]bool, name string, src, dst *T) {
	if src != nil && !set[name] {
		*dst = *src
	}
}
