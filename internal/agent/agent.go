// Package agent собирает метрики runtime и системы и отправляет их на сервер.
package agent

import (
	"context"
	"crypto/rsa"
	"fmt"
	"math/rand"
	"runtime"
	"strconv"
	"sync"
	"sync/atomic"
	"time"

	"github.com/shirou/gopsutil/v4/cpu"
	"github.com/shirou/gopsutil/v4/mem"
	"go.uber.org/zap"

	"github.com/mgfan1/go-metrics/internal/config"
	"github.com/mgfan1/go-metrics/internal/idempotency"
	models "github.com/mgfan1/go-metrics/internal/model"
	"github.com/mgfan1/go-metrics/internal/retry"
)

const (
	minPartSize     = 10
	shutdownTimeout = 5 * time.Second
	requestTimeout  = 5 * time.Second
)

type reportJob struct {
	key   string
	batch []models.Metrics
}

type transport interface {
	send(ctx context.Context, key string, batch []models.Metrics) error
	retriable(err error) bool
	close()
}

type pendingPollCount struct {
	mu    sync.Mutex
	key   string
	delta int64
}

// Agent опрашивает метрики и отправляет их на сервер батчами через пул воркеров.
type Agent struct {
	pollInterval    time.Duration
	reportInterval  time.Duration
	shutdownTimeout time.Duration
	rateLimit       int
	transport       transport
	mu              sync.RWMutex
	gauges          map[string]float64
	pollCount       atomic.Int64
	pending         pendingPollCount
	log             *zap.Logger
	retrier         *retry.Retrier
}

// New создаёт агента по конфигурации cfg, с ключом pub тела HTTP-запросов шифруются, nil отправляет их открытыми.
func New(cfg config.Agent, pub *rsa.PublicKey, log *zap.Logger) (*Agent, error) {
	rateLimit := max(cfg.RateLimit, 1)

	var tr transport
	switch cfg.Protocol {
	case config.ProtocolGRPC:
		if cfg.Key != "" || cfg.CryptoKey != "" {
			log.Warn("по gRPC метрики уходят без подписи и шифрования, ключи используются только для HTTP")
		}

		grpcTr, err := newGRPCTransport(cfg.GRPCAddr)
		if err != nil {
			return nil, err
		}
		tr = grpcTr
	case config.ProtocolHTTP, "":
		if pub != nil {
			log.Info("метрики шифруются публичным ключом", zap.String("file", cfg.CryptoKey))
		}
		tr = newHTTPTransport(cfg.Addr, cfg.Key, pub, rateLimit)
	default:
		return nil, fmt.Errorf("неизвестный протокол %q, ожидается http или grpc", cfg.Protocol)
	}

	return &Agent{
		pollInterval:    cfg.PollInterval,
		reportInterval:  cfg.ReportInterval,
		shutdownTimeout: shutdownTimeout,
		rateLimit:       rateLimit,
		transport:       tr,
		gauges:          make(map[string]float64),
		log:             log,
		retrier:         retry.New(log),
	}, nil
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
	// перезаписал бы свежие gauge.
	close(jobs)
	pool.Wait()

	last := a.lastJobs()
	final := make(chan reportJob, len(last))
	for _, j := range last {
		final <- j
	}
	close(final)
	a.runWorkers(sendCtx, final)

	if key, delta := a.unconfirmed(); key != "" {
		a.log.Warn("сервер не подтвердил PollCount, он мог не дойти", zap.Int64("delta", delta))
	}

	a.transport.close()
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
	key, delta := a.takePollCount()

	a.mu.RLock()
	batch := make([]models.Metrics, 0, len(a.gauges)+1)
	batch = append(batch, pollCountMetric(delta))
	for name, value := range a.gauges {
		batch = append(batch, models.Metrics{ID: name, MType: models.Gauge, Value: &value})
	}
	a.mu.RUnlock()

	return reportJob{key: key, batch: batch}
}

func (a *Agent) lastJobs() []reportJob {
	jobs := split(a.snapshot(), a.rateLimit)

	// снимок мог повторить неподтверждённый PollCount, тогда накопленное после него уходит отдельным батчем
	if rest := a.pollCount.Swap(0); rest != 0 {
		jobs = append(jobs, reportJob{key: idempotency.NewKey(), batch: []models.Metrics{pollCountMetric(rest)}})
	}

	return jobs
}

func (a *Agent) takePollCount() (string, int64) {
	a.pending.mu.Lock()
	defer a.pending.mu.Unlock()

	if a.pending.key == "" {
		a.pending.key, a.pending.delta = idempotency.NewKey(), a.pollCount.Swap(0)
	}

	return a.pending.key, a.pending.delta
}

func (a *Agent) confirm(key string) {
	a.pending.mu.Lock()
	defer a.pending.mu.Unlock()

	if key != "" && key == a.pending.key {
		a.pending.key, a.pending.delta = "", 0
	}
}

func (a *Agent) unconfirmed() (string, int64) {
	a.pending.mu.Lock()
	defer a.pending.mu.Unlock()

	return a.pending.key, a.pending.delta
}

func pollCountMetric(delta int64) models.Metrics {
	return models.Metrics{ID: "PollCount", MType: models.Counter, Delta: &delta}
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
	// PollCount первый в снимке, поэтому ключ нужен только первой части
	jobs[0].key = j.key

	return jobs
}

func (a *Agent) deliver(ctx context.Context, j reportJob, log *zap.Logger) {
	err := a.retrier.Do(ctx, a.transport.retriable, func() error { return a.transport.send(ctx, j.key, j.batch) })
	if err != nil {
		log.Warn("не отправил метрики", zap.Int("count", len(j.batch)), zap.Error(err))
		return
	}

	a.confirm(j.key)
}
