package db

import (
	"context"
	"time"

	"github.com/digitalocean/tester/telemetry"
	"github.com/jackc/pgx/v5"
	"github.com/jackc/pgx/v5/pgxpool"
	"go.opentelemetry.io/otel/metric"
)

// NewPool returns a connection pool for dsn that records
// tester.db.query.duration for every statement it runs. Like pgxpool.New it
// connects lazily.
func NewPool(ctx context.Context, dsn string) (*pgxpool.Pool, error) {
	cfg, err := pgxpool.ParseConfig(dsn)
	if err != nil {
		return nil, err
	}
	cfg.ConnConfig.Tracer = queryTracer{}
	return pgxpool.NewWithConfig(ctx, cfg)
}

// PoolStats returns a function that snapshots pool for
// telemetry.RegisterDBPoolMetrics.
func PoolStats(pool *pgxpool.Pool) func() telemetry.DBPoolStats {
	return func() telemetry.DBPoolStats {
		stat := pool.Stat()
		return telemetry.DBPoolStats{
			Used: int64(stat.AcquiredConns()),
			Idle: int64(stat.IdleConns()),
			Max:  int64(stat.MaxConns()),
			// pgx counts an acquire that had to wait in both AcquireCount
			// and EmptyAcquireCount; split them so the three do not overlap.
			ImmediateAcquires: stat.AcquireCount() - stat.EmptyAcquireCount(),
			WaitedAcquires:    stat.EmptyAcquireCount(),
			CanceledAcquires:  stat.CanceledAcquireCount(),
		}
	}
}

// queryTracer records tester.db.query.duration for every statement, by
// result. It is the one place every query passes through, so database errors
// are counted without wrapping each method of DB. A query that finds no rows
// is not an error here: pgx reports that from Scan, after the query ended.
type queryTracer struct{}

type queryStartKey struct{}

func (queryTracer) TraceQueryStart(ctx context.Context, _ *pgx.Conn, _ pgx.TraceQueryStartData) context.Context {
	return context.WithValue(ctx, queryStartKey{}, time.Now())
}

func (queryTracer) TraceQueryEnd(ctx context.Context, _ *pgx.Conn, data pgx.TraceQueryEndData) {
	start, ok := ctx.Value(queryStartKey{}).(time.Time)
	if !ok {
		return
	}
	result := telemetry.ResultOK
	if data.Err != nil {
		result = telemetry.ResultError
	}
	telemetry.DBQueryDuration.Record(ctx, telemetry.Seconds(time.Since(start)),
		metric.WithAttributes(telemetry.AttrResult.String(result)))
}
