package db

import (
	"context"
	"errors"
	"os"
	"testing"

	"github.com/digitalocean/tester/telemetry/telemetrytest"
	"github.com/jackc/pgx/v5"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
)

func TestQueryTracer_RecordsQueryDurationByResult(t *testing.T) {
	for _, tc := range []struct {
		name string
		err  error
		want string
	}{
		{name: "query succeeded", want: "ok"},
		{name: "query failed", err: errors.New("connection reset"), want: "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec := telemetrytest.Start(t)
			tracer := queryTracer{}

			ctx := tracer.TraceQueryStart(context.Background(), nil, pgx.TraceQueryStartData{SQL: "select 1"})
			tracer.TraceQueryEnd(ctx, nil, pgx.TraceQueryEndData{Err: tc.err})

			queries := rec.Points("tester.db.query.duration")
			require.Len(t, queries, 1)
			assert.Equal(t, map[string]string{"result": tc.want}, queries[0].Attrs)
			assert.Equal(t, uint64(1), queries[0].Count)
		})
	}
}

// End to end against Postgres: the pool NewPool builds really does report
// every statement through the tracer, and its stats really are the pool's.
func TestNewPool_TracesQueriesAndReportsStats(t *testing.T) {
	pgDSN := os.Getenv("PG_DSN")
	if pgDSN == "" {
		t.Skip("PG_DSN not set, skipping PG tests. Set PG_DSN to run this test.")
	}

	pool, err := NewPool(context.Background(), pgDSN)
	require.NoError(t, err)
	defer pool.Close()
	rec := telemetrytest.Start(t)

	_, err = pool.Exec(context.Background(), "select 1")
	require.NoError(t, err)
	_, err = pool.Exec(context.Background(), "select * from no_such_table")
	require.Error(t, err)

	assert.Equal(t, uint64(1), rec.Require("tester.db.query.duration", map[string]string{"result": "ok"}).Count)
	assert.Equal(t, uint64(1), rec.Require("tester.db.query.duration", map[string]string{"result": "error"}).Count)

	stats := PoolStats(pool)()
	assert.Equal(t, int64(pool.Config().MaxConns), stats.Max)
	assert.Equal(t, int64(0), stats.Used, "both connections were released")
	assert.GreaterOrEqual(t, stats.Idle, int64(1))
	assert.Equal(t, int64(2), stats.ImmediateAcquires+stats.WaitedAcquires)
	assert.Equal(t, int64(0), stats.CanceledAcquires)
}
