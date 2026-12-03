// Package agent собирает метрики runtime и системы и отправляет их на сервер.
package agent

import (
	"bytes"
	"context"
	"crypto/rsa"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"math/rand"
	"net"
	"net/http"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/mem"
	"go.uber.org/zap"

	"github.com/mgfan1/go-metrics/internal/compress"
	"github.com/mgfan1/go-metrics/internal/config"
	"github.com/mgfan1/go-metrics/internal/crypt"
	"github.com/mgfan1/go-metrics/internal/hash"
	models "github.com/mgfan1/go-metrics/internal/model"
	"github.com/mgfan1/go-metrics/internal/realip"
	"github.com/mgfan1/go-metrics/internal/retry"
)

const (
	minPartSize     = 10
	shutdownTimeout = 5 * time.Second
)

type reportJob struct {
	batch []models.Metrics
	delta int64
}

// Agent опрашивает метрики и отправляет их на сервер батчами через пул воркеров.
type Agent struct {
	baseURL         string
	pollInterval    time.Duration
	reportInterval  time.Duration
	shutdownTimeout time.Duration
	signKey         string
	pubKey          *rsa.PublicKey
	realIP          string
	rateLimit       int
	client          *http.Client
	mu              sync.RWMutex
	gauges          map[string]float64
	pollCount       atomic.Int64
	log             *zap.Logger
	retrier         *retry.Retrier
}

// New создаёт агента по конфигурации cfg, с ключом pub тела запросов шифруются, nil отправляет их открытыми.
func New(cfg config.Agent, pub *rsa.PublicKey, log *zap.Logger) *Agent {
	rateLimit := max(cfg.RateLimit, 1)

	transport := http.DefaultTransport.(*http.Transport).Clone()
	transport.MaxIdleConns = rateLimit
	transport.MaxIdleConnsPerHost = rateLimit
	transport.MaxConnsPerHost = rateLimit

	var ip string
	if local, err := realip.Local(cfg.Addr); err != nil {
		log.Warn("не определил IP-адрес хоста, заголовок X-Real-IP не отправляется", zap.Error(err))
	} else {
		ip = local.String()
	}

	return &Agent{
		baseURL:         "http://" + cfg.Addr,
		pollInterval:    cfg.PollInterval,
		reportInterval:  cfg.ReportInterval,
		shutdownTimeout: shutdownTimeout,
		signKey:         cfg.Key,
		pubKey:          pub,
		realIP:          ip,
		rateLimit:       rateLimit,
		client:          &http.Client{Timeout: 5 * time.Second, Transport: transport},
		gauges:          make(map[string]float64),
		log:             log,
		retrier:         retry.New(log),
	}
}

// Run собирает и отправляет метрики, пока не отменён ctx, затем за 5 сек досылает очередь, дожидается ответов на неё и отправляет последний снимок.
func (a *Agent) Run(ctx context.Context) {
	sendCtx, cancelSend := context.WithCancel(context.WithoutCancel(ctx))
	defer cancelSend()

	a.poll()
	a.pollSystem()

	jobs := make(chan reportJob, 2*a.rateLimit)

	var pool sync.WaitGroup
	pool.Go(func() { a.runWorkers(sendCtx, jobs) })

	var collectors sync.WaitGroup
	collectors.Go(func() { a.pollLoop(ctx, a.poll) })
	collectors.Go(func() { a.pollLoop(ctx, a.pollSystem) })
	collectors.Go(func() { a.reportLoop(ctx, jobs) })
	collectors.Wait()

	a.log.Info("агент останавливается, отправляю оставшиеся метрики", zap.String("cause", context.Cause(ctx).Error()))

	timer := time.AfterFunc(a.shutdownTimeout, cancelSend)
	defer timer.Stop()

	// Последний снимок уходит только после ответов на прежние батчи, иначе старый батч, который сервер обработал позже,
	// перезаписал бы свежие gauge. PollCount отклонённых батчей к этому моменту уже вернулся в счётчик и попадёт в снимок.
	close(jobs)
	pool.Wait()

	// split делит снимок не больше чем на rateLimit частей с разными метриками, их можно слать параллельно
	final := make(chan reportJob, a.rateLimit)
	for _, j := range split(a.snapshot(), a.rateLimit) {
		final <- j
	}
	close(final)
	a.runWorkers(sendCtx, final)

	a.client.CloseIdleConnections()
}

func (a *Agent) pollLoop(ctx context.Context, collect func()) {
	ticker := time.NewTicker(a.pollInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			collect()
		}
	}
}

func (a *Agent) reportLoop(ctx context.Context, jobs chan<- reportJob) {
	ticker := time.NewTicker(a.reportInterval)
	defer ticker.Stop()

	for {
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
			for _, j := range split(a.snapshot(), a.rateLimit) {
				select {
				case jobs <- j:
				case <-ctx.Done():
					a.pollCount.Add(j.delta)
					return
				}
			}
		}
	}
}

func (a *Agent) runWorkers(ctx context.Context, jobs <-chan reportJob) {
	var wg sync.WaitGroup

	for i := range a.rateLimit {
		log := a.log.With(zap.Int("worker", i+1))
		wg.Go(func() {
			for j := range jobs {
				a.deliver(ctx, j, log)
			}
		})
	}

	wg.Wait()
}

func (a *Agent) poll() {
	var m runtime.MemStats
	runtime.ReadMemStats(&m)

	a.mu.Lock()
	a.gauges["Alloc"] = float64(m.Alloc)
	a.gauges["BuckHashSys"] = float64(m.BuckHashSys)
	a.gauges["Frees"] = float64(m.Frees)
	a.gauges["GCCPUFraction"] = m.GCCPUFraction
	a.gauges["GCSys"] = float64(m.GCSys)
	a.gauges["HeapAlloc"] = float64(m.HeapAlloc)
	a.gauges["HeapIdle"] = float64(m.HeapIdle)
	a.gauges["HeapInuse"] = float64(m.HeapInuse)
	a.gauges["HeapObjects"] = float64(m.HeapObjects)
	a.gauges["HeapReleased"] = float64(m.HeapReleased)
	a.gauges["HeapSys"] = float64(m.HeapSys)
	a.gauges["LastGC"] = float64(m.LastGC)
	a.gauges["Lookups"] = float64(m.Lookups)
	a.gauges["MCacheInuse"] = float64(m.MCacheInuse)
	a.gauges["MCacheSys"] = float64(m.MCacheSys)
	a.gauges["MSpanInuse"] = float64(m.MSpanInuse)
	a.gauges["MSpanSys"] = float64(m.MSpanSys)
	a.gauges["Mallocs"] = float64(m.Mallocs)
	a.gauges["NextGC"] = float64(m.NextGC)
	a.gauges["NumForcedGC"] = float64(m.NumForcedGC)
	a.gauges["NumGC"] = float64(m.NumGC)
	a.gauges["OtherSys"] = float64(m.OtherSys)
	a.gauges["PauseTotalNs"] = float64(m.PauseTotalNs)
	a.gauges["StackInuse"] = float64(m.StackInuse)
	a.gauges["StackSys"] = float64(m.StackSys)
	a.gauges["Sys"] = float64(m.Sys)
	a.gauges["TotalAlloc"] = float64(m.TotalAlloc)
	a.gauges["RandomValue"] = rand.Float64()
	a.mu.Unlock()

	a.pollCount.Add(1)
}

func (a *Agent) pollSystem() {
	collected := make(map[string]float64, 3)

	if vm, err := mem.VirtualMemory(); err != nil {
		a.log.Warn("не собрал метрики памяти", zap.Error(err))
	} else {
		collected["TotalMemory"] = float64(vm.Total)
		collected["FreeMemory"] = float64(vm.Free)
	}

	if loads, err := cpu.Percent(0, true); err != nil {
		a.log.Warn("не снял загрузку CPU", zap.Error(err))
	} else {
		for i, load := range loads {
			collected["CPUutilization"+strconv.Itoa(i+1)] = load
		}
	}

	if len(collected) == 0 {
		return
	}

	a.mu.Lock()
	defer a.mu.Unlock()

	for name, value := range collected {
		a.gauges[name] = value
	}
}

func (a *Agent) snapshot() reportJob {
	delta := a.pollCount.Swap(0)

	a.mu.RLock()
	batch := make([]models.Metrics, 0, len(a.gauges)+1)
	batch = append(batch, models.Metrics{ID: "PollCount", MType: models.Counter, Delta: &delta})
	for name, value := range a.gauges {
		batch = append(batch, models.Metrics{ID: name, MType: models.Gauge, Value: &value})
	}
	a.mu.RUnlock()

	return reportJob{batch: batch, delta: delta}
}

func split(j reportJob, parts int) []reportJob {
	if limit := (len(j.batch) + minPartSize - 1) / minPartSize; parts > limit {
		parts = limit
	}
	if parts < 2 {
		return []reportJob{j}
	}

	size := (len(j.batch) + parts - 1) / parts

	jobs := make([]reportJob, 0, parts)
	for start := 0; start < len(j.batch); start += size {
		jobs = append(jobs, reportJob{batch: j.batch[start:min(start+size, len(j.batch))]})
	}
	jobs[0].delta = j.delta

	return jobs
}

func (a *Agent) deliver(ctx context.Context, j reportJob, log *zap.Logger) {
	err := a.retrier.Do(ctx, retriableSend, func() error { return a.send(ctx, j.batch) })
	if err == nil {
		return
	}

	a.pollCount.Add(j.delta)
	log.Warn("не отправил метрики", zap.Int("count", len(j.batch)), zap.Error(err))
}

func retriableSend(err error) bool {
	var netErr net.Error
	return errors.As(err, &netErr)
}

func (a *Agent) send(ctx context.Context, batch []models.Metrics) error {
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
	if a.pubKey != nil {
		sealedKey, payload, err = crypt.Encrypt(a.pubKey, payload)
		if err != nil {
			return err
		}
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, a.baseURL+"/updates/", bytes.NewReader(payload))
	if err != nil {
		return err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Content-Encoding", "gzip")
	if a.signKey != "" {
		req.Header.Set(hash.Header, hash.Sign(body, a.signKey))
	}
	if sealedKey != "" {
		req.Header.Set(crypt.Header, sealedKey)
	}
	if a.realIP != "" {
		req.Header.Set(realip.Header, a.realIP)
	}

	resp, err := a.client.Do(req)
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
