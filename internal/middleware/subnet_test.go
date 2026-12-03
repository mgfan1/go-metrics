package middleware

import (
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"github.com/stretchr/testify/assert"
	"go.uber.org/zap"

	"github.com/mgfan1/go-metrics/internal/realip"
)

func TestTrustedSubnet(t *testing.T) {
	subnet := netip.MustParsePrefix("10.0.0.0/8")

	cases := []struct {
		name   string
		subnet netip.Prefix
		ip     string
		want   int
	}{
		{"агент из подсети", subnet, "10.1.2.3", http.StatusOK},
		{"агент вне подсети", subnet, "192.168.1.10", http.StatusForbidden},
		{"нет заголовка", subnet, "", http.StatusForbidden},
		{"проверка выключена", netip.Prefix{}, "", http.StatusOK},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			called := false
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				w.WriteHeader(http.StatusOK)
			})

			req := httptest.NewRequest(http.MethodPost, "/updates/", nil)
			if c.ip != "" {
				req.Header.Set(realip.Header, c.ip)
			}
			rec := httptest.NewRecorder()

			TrustedSubnet(c.subnet, zap.NewNop())(next).ServeHTTP(rec, req)

			assert.Equal(t, c.want, rec.Code)
			assert.Equal(t, c.want == http.StatusOK, called)
		})
	}
}
