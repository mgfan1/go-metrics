package storage

import "time"

// KeyTTL задаёт, сколько хранилище помнит ключи применённых батчей.
const KeyTTL = time.Hour

type batchKeys struct {
	seen  map[string]struct{}
	order []appliedKey
}

type appliedKey struct {
	key string
	at  time.Time
}

func (k *batchKeys) add(key string, now time.Time) bool {
	if key == "" {
		return true
	}

	k.forget(now.Add(-KeyTTL))

	if _, ok := k.seen[key]; ok {
		return false
	}

	if k.seen == nil {
		k.seen = make(map[string]struct{})
	}
	k.seen[key] = struct{}{}
	k.order = append(k.order, appliedKey{key: key, at: now})

	return true
}

func (k *batchKeys) forget(before time.Time) {
	n := 0
	for n < len(k.order) && k.order[n].at.Before(before) {
		delete(k.seen, k.order[n].key)
		n++
	}
	k.order = k.order[n:]
}
