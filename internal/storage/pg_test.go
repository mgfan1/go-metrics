package storage

import (
	"context"
	"database/sql"
	"database/sql/driver"
	"errors"
	"fmt"
	"net"
	"os"
	"strings"
	"syscall"
	"testing"

	"github.com/jackc/pgerrcode"
	"github.com/jackc/pgx/v5/pgconn"
	_ "github.com/jackc/pgx/v5/stdlib"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/zap"

	models "github.com/mgfan1/go-metrics/internal/model"
)

const defaultTestDSN = "postgres://metrics:metrics@localhost:5432/metrics?sslmode=disable"

func openTestDB(t *testing.T) *sql.DB {
	t.Helper()

	dsn := defaultTestDSN
	if v, ok := os.LookupEnv("TEST_DATABASE_DSN"); ok {
		dsn = v
	}

	db, err := sql.Open("pgx", dsn)
	if err != nil {
		t.Skipf("нет базы для теста: %v", err)
	}
	if err := db.PingContext(t.Context()); err != nil {
		db.Close()
		t.Skipf("нет базы для теста: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	return db
}

func newPGStorage(t *testing.T) *PGStorage {
	t.Helper()

	db := openTestDB(t)

	store, err := NewPGStorage(t.Context(), db, zap.NewNop())
	require.NoError(t, err)

	_, err = db.ExecContext(t.Context(), "TRUNCATE TABLE metrics")
	require.NoError(t, err)

	return store
}

func TestPGGaugeReplaces(t *testing.T) {
	ctx := t.Context()
	s := newPGStorage(t)

	require.NoError(t, s.UpdateGauge(ctx, "Alloc", 100.5))
	require.NoError(t, s.UpdateGauge(ctx, "Alloc", 42.1))

	got, err := s.Gauge(ctx, "Alloc")
	require.NoError(t, err)
	assert.Equal(t, 42.1, got)
}

func TestPGCounterAccumulates(t *testing.T) {
	ctx := t.Context()
	s := newPGStorage(t)

	require.NoError(t, s.AddCounter(ctx, "PollCount", 5))
	require.NoError(t, s.AddCounter(ctx, "PollCount", 3))

	got, err := s.Counter(ctx, "PollCount")
	require.NoError(t, err)
	assert.Equal(t, int64(8), got)
}

func TestPGMissingMetric(t *testing.T) {
	ctx := t.Context()
	s := newPGStorage(t)

	_, err := s.Gauge(ctx, "nope")
	assert.ErrorIs(t, err, ErrNotFound)

	_, err = s.Counter(ctx, "nope")
	assert.ErrorIs(t, err, ErrNotFound)
}

func TestPGSnapshot(t *testing.T) {
	ctx := t.Context()
	s := newPGStorage(t)

	require.NoError(t, s.UpdateGauge(ctx, "Alloc", 13.5))
	require.NoError(t, s.AddCounter(ctx, "PollCount", 7))

	gauges, counters, err := s.Snapshot(ctx)
	require.NoError(t, err)

	assert.Equal(t, map[string]float64{"Alloc": 13.5}, gauges)
	assert.Equal(t, map[string]int64{"PollCount": 7}, counters)
}

func TestPGSameNameDifferentTypes(t *testing.T) {
	ctx := t.Context()
	s := newPGStorage(t)

	require.NoError(t, s.UpdateGauge(ctx, "Same", 1.5))
	require.NoError(t, s.AddCounter(ctx, "Same", 2))

	gauge, err := s.Gauge(ctx, "Same")
	require.NoError(t, err)
	assert.Equal(t, 1.5, gauge)

	counter, err := s.Counter(ctx, "Same")
	require.NoError(t, err)
	assert.Equal(t, int64(2), counter)
}

func TestPGUpdateBatchWithDuplicates(t *testing.T) {
	ctx := t.Context()
	s := newPGStorage(t)

	batch := []models.Metrics{
		counter("PollCount", 5),
		gauge("Alloc", 1.5),
		counter("PollCount", 3),
		gauge("Alloc", 42.1),
	}
	require.NoError(t, s.UpdateBatch(ctx, batch), "дубликаты ID в батче не должны ломать транзакцию")

	got, err := s.Counter(ctx, "PollCount")
	require.NoError(t, err)
	assert.Equal(t, int64(8), got)

	value, err := s.Gauge(ctx, "Alloc")
	require.NoError(t, err)
	assert.Equal(t, 42.1, value)
}

func TestCollapseBatch(t *testing.T) {
	batch := []models.Metrics{
		counter("PollCount", 5),
		gauge("Alloc", 1.5),
		counter("PollCount", 3),
		gauge("Alloc", 42.1),
		counter("Alloc", 4),
		{ID: "Lost", MType: models.Gauge},
		{ID: "Lost", MType: models.Counter},
	}

	assert.Equal(t, []models.Metrics{
		counter("Alloc", 4),
		counter("PollCount", 8),
		gauge("Alloc", 42.1),
	}, collapseBatch(batch))
}

func TestPGUpdateBatchEmpty(t *testing.T) {
	ctx := t.Context()
	s := newPGStorage(t)

	require.NoError(t, s.UpdateBatch(ctx, nil))

	gauges, counters, err := s.Snapshot(ctx)
	require.NoError(t, err)
	assert.Empty(t, gauges)
	assert.Empty(t, counters)
}

func TestPGUpdateBatchRollsBackOnError(t *testing.T) {
	ctx := t.Context()
	s := newPGStorage(t)

	batch := []models.Metrics{
		gauge("Alloc", 1.5),
		gauge(strings.Repeat("x", 300), 2.5),
	}
	require.Error(t, s.UpdateBatch(ctx, batch), "имя длиннее varchar(255) должно ломать батч")

	_, err := s.Gauge(ctx, "Alloc")
	assert.ErrorIs(t, err, ErrNotFound, "метрика из упавшего батча не должна остаться в таблице")
}

func TestPGMigrationsAreIdempotent(t *testing.T) {
	newPGStorage(t)

	db := openTestDB(t)
	_, err := NewPGStorage(t.Context(), db, zap.NewNop())
	assert.NoError(t, err, "повторный запуск миграций не должен быть ошибкой")
}

func TestRetriablePG(t *testing.T) {
	cases := []struct {
		name string
		err  error
		want bool
	}{
		{"обрыв соединения", &pgconn.PgError{Code: pgerrcode.ConnectionException}, true},
		{"сбой при установлении соединения", &pgconn.PgError{Code: pgerrcode.SQLClientUnableToEstablishSQLConnection}, true},
		{"взаимная блокировка", &pgconn.PgError{Code: pgerrcode.DeadlockDetected}, true},
		{"сбой сериализации", &pgconn.PgError{Code: pgerrcode.SerializationFailure}, true},
		{"база ещё не принимает соединения", &pgconn.PgError{Code: pgerrcode.CannotConnectNow}, true},
		{"база выключена администратором", &pgconn.PgError{Code: pgerrcode.AdminShutdown}, true},
		{"нет свободных подключений", &pgconn.PgError{Code: pgerrcode.TooManyConnections}, true},
		{"нарушение уникальности", &pgconn.PgError{Code: pgerrcode.UniqueViolation}, false},
		{"значение не влезло в колонку", &pgconn.PgError{Code: pgerrcode.StringDataRightTruncationDataException}, false},
		{"запрос отменён", &pgconn.PgError{Code: pgerrcode.QueryCanceled}, false},
		{"обёрнутая ошибка сети", fmt.Errorf("не подключился: %w", &net.OpError{Err: syscall.ECONNREFUSED}), true},
		{"разорванное соединение пула", driver.ErrBadConn, true},
		{"обычная ошибка", errors.New("сбой"), false},
		{"отмена контекста", context.Canceled, false},
		{"без ошибки", nil, false},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			assert.Equal(t, c.want, retriablePG(c.err))
		})
	}
}
