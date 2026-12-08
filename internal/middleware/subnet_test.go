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
	direct := realip.Trust{Subnet: netip.MustParsePrefix("10.0.0.0/8")}
	proxied := realip.Trust{Subnet: direct.Subnet, Proxy: netip.MustParsePrefix("192.168.0.0/16")}

	cases := []struct {
		name   string
		trust  realip.Trust
		remote string
		ip     string
		want   int
	}{
		{"агент из подсети", direct, "10.1.2.3:5000", "", http.StatusOK},
		{"агент вне подсети", direct, "172.16.0.1:5000", "", http.StatusForbidden},
		{"заголовок без прокси не учитывается", direct, "172.16.0.1:5000", "10.1.2.3", http.StatusForbidden},
		{"агент из подсети за прокси", proxied, "192.168.1.1:5000", "10.1.2.3", http.StatusOK},
		{"агент вне подсети за прокси", proxied, "192.168.1.1:5000", "172.16.0.1", http.StatusForbidden},
		{"прокси не передал адрес", proxied, "192.168.1.1:5000", "", http.StatusForbidden},
		{"проверка выключена", realip.Trust{}, "172.16.0.1:5000", "", http.StatusOK},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			called := false
			next := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				called = true
				w.WriteHeader(http.StatusOK)
			})

			req := httptest.NewRequest(http.MethodPost, "/updates/", nil)
			req.RemoteAddr = c.remote
			if c.ip != "" {
				req.Header.Set(realip.Header, c.ip)
			}
			rec := httptest.NewRecorder()

			TrustedSubnet(c.trust, zap.NewNop())(next).ServeHTTP(rec, req)

			assert.Equal(t, c.want, rec.Code)
			assert.Equal(t, c.want == http.StatusOK, called)
		})
	}
}
