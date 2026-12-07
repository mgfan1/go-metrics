package server

import (
	"context"
	"io"
	"net"
	"net/http"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"
)

func freeAddr(t *testing.T) string {
	t.Helper()

	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	addr := l.Addr().String()
	require.NoError(t, l.Close())
	return addr
}

func TestRunFinishesStartedRequest(t *testing.T) {
	started := make(chan struct{})
	release := make(chan struct{})
	var once sync.Once
	releaseAll := func() { once.Do(func() { close(release) }) }
	t.Cleanup(releaseAll)

	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path == "/slow" {
			close(started)
			<-release
		}
		_, _ = io.WriteString(w, "готово")
	})

	addr := freeAddr(t)
	srv := New(addr, handler, zap.NewNop())

	ctx, cancel := context.WithCancel(t.Context())
	stopped := make(chan error, 1)
	go func() { stopped <- srv.Run(ctx) }()

	require.Eventually(t, func() bool {
		resp, err := http.Get("http://" + addr + "/")
		if err != nil {
			return false
		}
		_ = resp.Body.Close()
		return true
	}, 2*time.Second, 10*time.Millisecond, "сервер не запустился")

	type result struct {
		body string
		err  error
	}
	answer := make(chan result, 1)
	go func() {
		resp, err := http.Get("http://" + addr + "/slow")
		if err != nil {
			answer <- result{err: err}
			return
		}
		defer resp.Body.Close()
		body, err := io.ReadAll(resp.Body)
		answer <- result{body: string(body), err: err}
	}()

	select {
	case <-started:
	case got := <-answer:
		t.Fatalf("запрос не дошёл до хендлера: %v", got.err)
	case <-time.After(2 * time.Second):
		t.Fatal("запрос не дошёл до хендлера")
	}
	cancel()

	select {
	case <-stopped:
		t.Fatal("сервер остановился, не закончив начатый запрос")
	case <-time.After(100 * time.Millisecond):
	}

	releaseAll()

	var got result
	select {
	case got = <-answer:
	case <-time.After(2 * time.Second):
		t.Fatal("клиент не получил ответ")
	}
	require.NoError(t, got.err)
	assert.Equal(t, "готово", got.body)

	select {
	case err := <-stopped:
		assert.NoError(t, err)
	case <-time.After(2 * time.Second):
		t.Fatal("сервер не остановился")
	}
}

func TestRunFailsOnBusyAddress(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	require.NoError(t, err)
	defer l.Close()

	srv := New(l.Addr().String(), http.NotFoundHandler(), zap.NewNop())

	assert.Error(t, srv.Run(t.Context()))
}
