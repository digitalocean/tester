package telemetry

import (
	"testing"

	"github.com/digitalocean/tester"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

func TestSetPackageLabels_Rejects(t *testing.T) {
	t.Cleanup(func() { require.NoError(t, SetPackageLabels(nil)) })

	for _, bad := range []string{"", "has-dash", "1digit", "__reserved", "package", "name", "state", "result", "task", "method", "route", "status"} {
		err := SetPackageLabels([]*tester.Package{{Name: "p", MetricLabels: map[string]string{bad: "x"}}})
		assert.Error(t, err, "label %q should be rejected", bad)
	}
	assert.NoError(t, SetPackageLabels([]*tester.Package{
		{Name: "p", MetricLabels: map[string]string{"tier": "fast", "region": "ric1"}},
	}))
}

func TestPackageAttrs(t *testing.T) {
	t.Cleanup(func() { require.NoError(t, SetPackageLabels(nil)) })

	// Before any configuration, only the caller's attributes are used.
	set := attribute.NewSet(attribute.String("package", "fast"))
	assertAttrs(t, PackageAttrs("fast", attribute.String("package", "fast")), set)

	require.NoError(t, SetPackageLabels([]*tester.Package{
		{Name: "fast", MetricLabels: map[string]string{"tier": "fast", "region": "ric1"}},
		{Name: "plain"},
	}))

	assertAttrs(t, PackageAttrs("fast", attribute.String("package", "fast")), attribute.NewSet(
		attribute.String("package", "fast"),
		attribute.String("region", "ric1"),
		attribute.String("tier", "fast"),
	))
	// A package without labels, and one tester does not know, get no extras.
	assertAttrs(t, PackageAttrs("plain", attribute.String("package", "plain")), attribute.NewSet(attribute.String("package", "plain")))
	assertAttrs(t, PackageAttrs("gone", attribute.String("package", "gone")), attribute.NewSet(attribute.String("package", "gone")))
}

func assertAttrs(t *testing.T, opt metric.MeasurementOption, want attribute.Set) {
	t.Helper()
	got := metric.NewAddConfig([]metric.AddOption{opt}).Attributes()
	assert.True(t, got.Equals(&want), "got %v, want %v", got.Encoded(attribute.DefaultEncoder()), want.Encoded(attribute.DefaultEncoder()))
}
