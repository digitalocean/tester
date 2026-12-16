// Package telemetrytest lets tests in other packages assert on what tester's
// instruments recorded, so a call site that stops recording fails a test
// instead of going unnoticed until a dashboard is empty.
package telemetrytest

import (
	"context"
	"fmt"
	"maps"
	"testing"

	"github.com/digitalocean/tester/telemetry"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric/noop"
	sdkmetric "go.opentelemetry.io/otel/sdk/metric"
	"go.opentelemetry.io/otel/sdk/metric/metricdata"
)

// Recorder collects everything recorded on tester's instruments since Start.
type Recorder struct {
	t      testing.TB
	reader *sdkmetric.ManualReader
}

// Point is one series of a metric.
type Point struct {
	// Attrs holds the series' attributes, values rendered as strings.
	Attrs map[string]string
	// Value is the counter or gauge value, or the sum of a histogram.
	Value float64
	// Count is the number of observations of a histogram, 0 otherwise.
	Count uint64
}

// Start points tester's instruments at an in-memory reader until the test
// ends. The instruments are process-wide, so tests that use a Recorder must
// not run in parallel with each other.
func Start(t testing.TB) *Recorder {
	t.Helper()
	reader := sdkmetric.NewManualReader()
	telemetry.Use(sdkmetric.NewMeterProvider(sdkmetric.WithReader(reader)))
	t.Cleanup(func() { telemetry.Use(noop.NewMeterProvider()) })
	return &Recorder{t: t, reader: reader}
}

// Points returns every series recorded for the metric called name, or nil
// when nothing was recorded.
func (r *Recorder) Points(name string) []Point {
	r.t.Helper()
	var rm metricdata.ResourceMetrics
	if err := r.reader.Collect(context.Background(), &rm); err != nil {
		r.t.Fatalf("collecting metrics: %s", err)
	}
	for _, sm := range rm.ScopeMetrics {
		for _, m := range sm.Metrics {
			if m.Name == name {
				return points(r.t, m)
			}
		}
	}
	return nil
}

// Point returns the series of the metric called name whose attributes are
// exactly attrs.
func (r *Recorder) Point(name string, attrs map[string]string) (Point, bool) {
	r.t.Helper()
	for _, p := range r.Points(name) {
		if maps.Equal(p.Attrs, attrs) {
			return p, true
		}
	}
	return Point{}, false
}

// Require returns the series of the metric called name whose attributes are
// exactly attrs, and fails the test when there is none.
func (r *Recorder) Require(name string, attrs map[string]string) Point {
	r.t.Helper()
	p, ok := r.Point(name, attrs)
	if !ok {
		r.t.Fatalf("no %s series with attributes %v; recorded: %v", name, attrs, r.Points(name))
	}
	return p
}

func points(t testing.TB, m metricdata.Metrics) []Point {
	t.Helper()
	var out []Point
	switch data := m.Data.(type) {
	case metricdata.Sum[int64]:
		for _, dp := range data.DataPoints {
			out = append(out, Point{Attrs: attrs(dp.Attributes), Value: float64(dp.Value)})
		}
	case metricdata.Sum[float64]:
		for _, dp := range data.DataPoints {
			out = append(out, Point{Attrs: attrs(dp.Attributes), Value: dp.Value})
		}
	case metricdata.Gauge[int64]:
		for _, dp := range data.DataPoints {
			out = append(out, Point{Attrs: attrs(dp.Attributes), Value: float64(dp.Value)})
		}
	case metricdata.Gauge[float64]:
		for _, dp := range data.DataPoints {
			out = append(out, Point{Attrs: attrs(dp.Attributes), Value: dp.Value})
		}
	case metricdata.Histogram[float64]:
		for _, dp := range data.DataPoints {
			out = append(out, Point{Attrs: attrs(dp.Attributes), Value: dp.Sum, Count: dp.Count})
		}
	default:
		t.Fatalf("telemetrytest: unsupported data type %T for %s", m.Data, m.Name)
	}
	return out
}

func attrs(set attribute.Set) map[string]string {
	out := make(map[string]string, set.Len())
	for _, kv := range set.ToSlice() {
		out[string(kv.Key)] = kv.Value.Emit()
	}
	return out
}

// String renders a point for failure messages.
func (p Point) String() string {
	return fmt.Sprintf("%v=%g(n=%d)", p.Attrs, p.Value, p.Count)
}
