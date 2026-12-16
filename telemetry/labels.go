package telemetry

import (
	"fmt"
	"regexp"
	"sort"
	"sync/atomic"

	"github.com/digitalocean/tester"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/metric"
)

var labelNameRE = regexp.MustCompile(`^[a-zA-Z_][a-zA-Z0-9_]*$`)

// reservedLabels are attribute names tester sets itself.
var reservedLabels = map[string]bool{
	string(AttrPackage): true,
	string(AttrName):    true,
	string(AttrState):   true,
	string(AttrResult):  true,
	string(AttrTask):    true,
	string(AttrMethod):  true,
	string(AttrRoute):   true,
	string(AttrStatus):  true,
}

// packageLabels holds the configured metric_labels per package, already as
// attributes in a stable order. It is replaced as a whole, so readers on other
// goroutines never see a half-built map.
var packageLabels atomic.Pointer[map[string][]attribute.KeyValue]

// SetPackageLabels validates the metric_labels of packages and makes them the
// extra attributes PackageAttrs adds. Call it once at startup, before anything
// records, so a bad config fails early with a clear message.
func SetPackageLabels(packages []*tester.Package) error {
	labels := make(map[string][]attribute.KeyValue, len(packages))
	for _, pkg := range packages {
		names := make([]string, 0, len(pkg.MetricLabels))
		for name := range pkg.MetricLabels {
			if !labelNameRE.MatchString(name) {
				return fmt.Errorf("package %q: metric label %q is not a valid label name", pkg.Name, name)
			}
			if len(name) >= 2 && name[:2] == "__" {
				return fmt.Errorf("package %q: metric label %q uses the reserved __ prefix", pkg.Name, name)
			}
			if reservedLabels[name] {
				return fmt.Errorf("package %q: metric label %q is set by tester and cannot be configured", pkg.Name, name)
			}
			names = append(names, name)
		}
		sort.Strings(names)
		kvs := make([]attribute.KeyValue, 0, len(names))
		for _, name := range names {
			kvs = append(kvs, attribute.String(name, pkg.MetricLabels[name]))
		}
		if len(kvs) > 0 {
			labels[pkg.Name] = kvs
		}
	}
	packageLabels.Store(&labels)
	return nil
}

// PackageAttrs returns the measurement option for attrs plus the metric_labels
// configured for pkg. A package with no metric_labels, and every package before
// SetPackageLabels is called, gets just attrs. Use it on every measurement that
// belongs to a package, so one set of labels follows the package everywhere.
func PackageAttrs(pkg string, attrs ...attribute.KeyValue) metric.MeasurementOption {
	if labels := packageLabels.Load(); labels != nil {
		attrs = append(attrs, (*labels)[pkg]...)
	}
	return metric.WithAttributes(attrs...)
}
