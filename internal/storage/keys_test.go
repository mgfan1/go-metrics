package storage

import (
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	models "github.com/mgfan1/go-metrics/internal/model"
)

func TestBatchKeys(t *testing.T) {
	var keys batchKeys
	start := time.Now()

	assert.True(t, keys.add("первый", start))
	assert.False(t, keys.add("первый", start.Add(time.Minute)), "ключ в пределах KeyTTL уже применён")
	assert.True(t, keys.add("второй", start.Add(2*time.Minute)))
	assert.True(t, keys.add("", start), "батч без ключа применяется всегда")
	assert.True(t, keys.add("", start))

	later := start.Add(KeyTTL + time.Minute + time.Second)
	assert.True(t, keys.add("первый", later))
	assert.False(t, keys.add("второй", later))
	assert.Len(t, keys.order, 2)
}

func TestMemStorageUpdateBatchSkipsAppliedKey(t *testing.T) {
	ctx := t.Context()
	s := NewMemStorage()
	batch := []models.Metrics{counter("PollCount", 5), gauge("Alloc", 1.5)}

	applied, err := s.UpdateBatch(ctx, "batch-1", batch)
	require.NoError(t, err)
	assert.True(t, applied)

	applied, err = s.UpdateBatch(ctx, "batch-1", []models.Metrics{counter("PollCount", 5), gauge("Alloc", 2.5)})
	require.NoError(t, err)
	assert.False(t, applied)

	got, err := s.Counter(ctx, "PollCount")
	require.NoError(t, err)
	assert.Equal(t, int64(5), got)

	value, err := s.Gauge(ctx, "Alloc")
	require.NoError(t, err)
	assert.Equal(t, 1.5, value, "повтор с тем же ключом не должен менять и gauge")
}

func TestMemStorageUpdateBatchConcurrentSameKey(t *testing.T) {
	s := NewMemStorage()

	var applied atomic.Int32
	var wg sync.WaitGroup
	for range 16 {
		wg.Go(func() {
			ok, err := s.UpdateBatch(t.Context(), "batch-1", []models.Metrics{counter("PollCount", 1)})
			assert.NoError(t, err)
			if ok {
				applied.Add(1)
			}
		})
	}
	wg.Wait()

	assert.Equal(t, int32(1), applied.Load())

	got, err := s.Counter(t.Context(), "PollCount")
	require.NoError(t, err)
	assert.Equal(t, int64(1), got)
}

func TestSyncRepositorySkipsSaveForAppliedKey(t *testing.T) {
	ctx := t.Context()
	path := filepath.Join(t.TempDir(), "metrics.json")
	repo := newFileStore(t, NewMemStorage(), path, false).SyncRepository()

	_, err := repo.UpdateBatch(ctx, "batch-1", []models.Metrics{counter("PollCount", 5)})
	require.NoError(t, err)
	require.NoError(t, os.Remove(path))

	applied, err := repo.UpdateBatch(ctx, "batch-1", []models.Metrics{counter("PollCount", 5)})
	require.NoError(t, err)
	assert.False(t, applied)
	assert.NoFileExists(t, path, "повтор ничего не изменил, и файл переписывать незачем")
}
