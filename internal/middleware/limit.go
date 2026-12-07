package middleware

import (
	"errors"
	"net/http"
)

// MaxBodySize ограничивает тело запроса и JSON после распаковки gzip. Батч агента занимает единицы килобайт, 1 МиБ хватает с большим запасом.
const MaxBodySize = 1 << 20

const tooLarge = "тело запроса больше допустимого размера"

// LimitBody отклоняет кодом 413 запрос с телом больше MaxBodySize. Если длина известна из Content-Length, запрос отклоняется до чтения тела, иначе чтение обрывается на пределе, а ошибку разбирает BadBody.
func LimitBody(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.ContentLength > MaxBodySize {
			http.Error(w, tooLarge, http.StatusRequestEntityTooLarge)
			return
		}

		r.Body = http.MaxBytesReader(w, r.Body, MaxBodySize)
		next.ServeHTTP(w, r)
	})
}

// BadBody отвечает на ошибку чтения или разбора тела запроса: 413, если тело упёрлось в предел MaxBodySize, иначе 400 с текстом msg.
func BadBody(w http.ResponseWriter, err error, msg string) {
	var maxBytes *http.MaxBytesError
	if errors.As(err, &maxBytes) {
		http.Error(w, tooLarge, http.StatusRequestEntityTooLarge)
		return
	}

	http.Error(w, msg, http.StatusBadRequest)
}
