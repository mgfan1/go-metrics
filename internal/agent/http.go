package agent

import (
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"

	"github.com/mgfan1/go-metrics/internal/compress"
	"github.com/mgfan1/go-metrics/internal/crypt"
	"github.com/mgfan1/go-metrics/internal/hash"
	models "github.com/mgfan1/go-metrics/internal/model"
	"github.com/mgfan1/go-metrics/internal/realip"
)

type httpTransport struct {
	baseURL string
	client  *http.Client
	signKey string
	pubKey  *rsa.PublicKey
	realIP  string
}

func newHTTPTransport(addr, signKey string, pub *rsa.PublicKey, rateLimit int, realIP string) *httpTransport {
	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = rateLimit
	transport.MaxIdleConnsPerHost = rateLimit
	transport.MaxConnsPerHost = rateLimit

	return &httpTransport{
		baseURL: "http://" + addr,
		client:  &http.Client{Timeout: requestTimeout, Transport: transport},
		signKey: signKey,
		pubKey:  pub,
		realIP:  realIP,
	}
}

func (t *httpTransport) send(ctx context.Context, batch []models.Metrics) error {
	body, err := json.Marshal(batch)
	if err != nil {
		return err
	}

	compressed, err := compress.Gzip(body)
	if err != nil {
		return err
	}

	payload := compressed.Bytes()
	var sealedKey string
	if t.pubKey != nil {
		sealedKey, payload, err = crypt.Encrypt(t.pubKey, payload)
		if err != nil {
			return err
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.baseURL+"/updates/", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	if t.signKey != "" {
		req.Header.Set(hash.Header, hash.Sign(body, t.signKey))
	}
	if sealedKey != "" {
		req.Header.Set(crypt.Header, sealedKey)
	}
	if t.realIP != "" {
		req.Header.Set(realip.Header, t.realIP)
	}

	resp, err := t.client.Do(req)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()

	_, _ = io.Copy(io.Discard, resp.Body)

	if resp.StatusCode != http.StatusOK {
		return fmt.Errorf("сервер ответил %s", resp.Status)
	}

	return nil
}

func (t *httpTransport) retriable(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr)
}

func (t *httpTransport) close() {
	t.client.CloseIdleConnections()
}
