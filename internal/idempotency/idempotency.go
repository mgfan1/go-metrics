// Package idempotency задаёт ключ батча, по которому сервер узнаёт повтор.
package idempotency

import "crypto/rand"

// Ключ передаётся в заголовке HTTP или в метаданных gRPC, длиннее MaxLen сервер его отклоняет.
const (
	Header      = "Idempotency-Key"
	MetadataKey = "idempotency-key"
	MaxLen      = 64
)

// NewKey возвращает новый случайный ключ из 26 символов base32.
func NewKey() string {
	return rand.Text()
}
