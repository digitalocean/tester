package tester

import (
	"fmt"
	"time"

	"github.com/google/uuid"
)

// TBState represents the completion state of a `testing.TB`.
type TBState string

const (
	// TBStatePassed represents a passed test.
	TBStatePassed TBState = "passed"
	// TBFailed represents a failed test.
	TBStateFailed TBState = "failed"
	// TBSkipped represents a skipped test.
	TBStateSkipped TBState = "skipped"
)

// TB is the representation of the common fields of a testing.TB.
type TB struct {
	Name       string    `json:"name"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	State      TBState   `json:"state"`
}

// Duration returns the run duration the Test.
func (c *TB) Duration() time.Duration {
	return c.FinishedAt.Sub(c.StartedAt)
}

type TBLog struct {
	Time   time.Time `json:"time"`
	Name   string    `json:"name"`
	Output []byte    `json:"output"`
}

// T represents the results of a `testing.T`.
type T struct {
	TB

	SubTs []*T `json:"sub_ts"`
}

// Test is a run of a `testing.T`.
type Test struct {
	ID      uuid.UUID `json:"id"`
	Package string    `json:"package"`
	RunID   uuid.UUID `json:"run_id"`

	Result *T      `json:"result"`
	Logs   []TBLog `json:"logs"`
}

// Run is the representation of a pending test or benchmark that has not
// completed.
type Run struct {
	ID         uuid.UUID `json:"id"`
	Package    string    `json:"package"`
	Args       []string  `json:"args"`
	Meta       RunMeta   `json:"meta"`
	EnqueuedAt time.Time `json:"enqueued_at"`
	StartedAt  time.Time `json:"started_at"`
	FinishedAt time.Time `json:"finished_at"`
	Tests      []*Test   `json:"tests"`
	Error      string    `json:"error"`
	// ResetCount is how many times the run has been reset after exceeding the
	// run timeout. The scheduler fails the run once this reaches its limit.
	ResetCount int `json:"reset_count"`
}

// Values for RunMeta.Trigger set by tester itself. Callers that enqueue runs
// through the API may use any other value.
const (
	// TriggerSchedule is a run enqueued by the scheduler.
	TriggerSchedule = "schedule"
	// TriggerManual is a run someone started without saying how.
	TriggerManual = "manual"
	// TriggerSlack is a run started with the Slack command.
	TriggerSlack = "slack"
)

// RunMeta is additional metadata associated with the run.
//
// Runner is set when a runner claims the run and cleared if the run is reset.
// The other fields are set when the run is enqueued, are never interpreted by
// tester, and survive a reset: they describe why the run exists, not who is
// working on it.
type RunMeta struct {
	Runner string `json:"runner"`
	// Trigger is what created the run, for example "schedule" or "slack".
	Trigger string `json:"trigger,omitempty"`
	// RequestedBy is who asked for the run, when someone did.
	RequestedBy string `json:"requested_by,omitempty"`
	// Reason is why they asked, as free text.
	Reason string `json:"reason,omitempty"`
	// Labels are free-form key-value pairs describing the run, for example
	// the customer team it runs as.
	Labels map[string]string `json:"labels,omitempty"`
}

func (r *Run) Duration() time.Duration {
	return r.FinishedAt.Sub(r.StartedAt)
}

// Package represents a go package that can be tested or benchmarked.
type Package struct {
	Name      string        `json:"name"`
	Path      string        `json:"path"`
	SHA256Sum string        `json:"sha256sum"`
	RunDelay  time.Duration `json:"run_delay"`
	Options   []Option      `json:"options"`
	// Schedule is an optional cron expression ("0 9 * * *", "@daily") that
	// replaces run_delay for this package: instead of running again a fixed
	// time after the last run, it runs at the times the expression names.
	Schedule string `json:"schedule,omitempty"`
	// Timezone is the IANA location Schedule is read in, for example
	// "America/Los_Angeles". Default UTC. Only valid with Schedule.
	Timezone string `json:"timezone,omitempty"`
	// RunTimeout overrides the scheduler's run_timeout for this package: how
	// long a claimed run may go without finishing before it is reset. A Go
	// duration string such as "3h".
	RunTimeout string `json:"run_timeout,omitempty"`
	// MaxResets overrides the scheduler's max_resets for this package.
	MaxResets *int `json:"max_resets,omitempty"`
	// MetricLabels are extra attributes added to every metric recorded for
	// this package, for example {"tier": "fast"}. Names are free-form;
	// tester does not interpret them.
	MetricLabels map[string]string `json:"metric_labels,omitempty"`
}

// Option represents an option for how a package can be run.
type Option struct {
	Name        string `json:"name"`
	Value       string `json:"value"`
	Description string `json:"description"`
	Default     string `json:"default"`
}

// String returns a string representation of the option.
func (o *Option) String() string {
	return fmt.Sprintf("-%s=%s", o.Name, o.Value)
}

// RunSummary aggregates the runs and test results that fall in the time
// bucket [Time, Time+Duration), grouped by package.
//
// A run is attributed to every bucket it was executing in, from started_at to
// finished_at (or now, if it is still running), so a long run shows up in
// several consecutive buckets. Its test results are only counted in the bucket
// it started in.
type RunSummary struct {
	Time           time.Time
	Duration       time.Duration
	PackageSummary map[string]*PackageSummary
}

func (s *RunSummary) NumRuns() int {
	var total int
	for _, pkgSummary := range s.PackageSummary {
		total += pkgSummary.NumRuns()
	}
	return total
}

func (s *RunSummary) NumErrorRuns() int {
	var total int
	for _, pkgSummary := range s.PackageSummary {
		total += pkgSummary.NumErrorRuns()
	}
	return total
}

func (s *RunSummary) NumRunningRuns() int {
	var total int
	for _, pkgSummary := range s.PackageSummary {
		total += pkgSummary.NumRunningRuns()
	}
	return total
}

func (s *RunSummary) NumPassedTests() int {
	var total int
	for _, pkgSummary := range s.PackageSummary {
		total += pkgSummary.NumPassedTests()
	}
	return total
}

func (s *RunSummary) PercentPassedTests() float64 {
	return float64(s.NumPassedTests()) / float64(s.NumTotalTests())
}

func (s *RunSummary) NumFailedTests() int {
	var total int
	for _, pkgSummary := range s.PackageSummary {
		total += pkgSummary.NumFailedTests()
	}
	return total
}

func (s *RunSummary) PercentFailedTests() float64 {
	return float64(s.NumFailedTests()) / float64(s.NumTotalTests())
}

func (s *RunSummary) NumSkippedTests() int {
	var total int
	for _, pkgSummary := range s.PackageSummary {
		total += pkgSummary.NumSkippedTests()
	}
	return total
}

func (s *RunSummary) PercentSkippedTests() float64 {
	return float64(s.NumSkippedTests()) / float64(s.NumTotalTests())
}

func (s *RunSummary) NumTotalTests() int {
	var (
		passed  int
		failed  int
		skipped int
	)
	for _, pkgSummary := range s.PackageSummary {
		passed += pkgSummary.NumPassedTests()
		failed += pkgSummary.NumFailedTests()
		skipped += pkgSummary.NumSkippedTests()
	}
	return passed + failed + skipped
}

// PackageSummary is the per-package part of a RunSummary.
//
// RunIDs holds every run of the package that did not error and was executing
// at some point during the bucket; RunningRunIDs is the subset of those that
// has not finished yet. ErrorRunIDs holds the runs that errored; they are
// disjoint from RunIDs and their tests are not counted. The test maps are
// keyed by test name and only contain tests of runs that started in this
// bucket.
type PackageSummary struct {
	Package       string
	RunIDs        []uuid.UUID
	RunningRunIDs []uuid.UUID
	ErrorRunIDs   []uuid.UUID
	PassedTests   map[string][]uuid.UUID
	FailedTests   map[string][]uuid.UUID
	SkippedTests  map[string][]uuid.UUID
}

func (s *PackageSummary) NumRuns() int {
	return len(s.RunIDs)
}

func (s *PackageSummary) NumErrorRuns() int {
	return len(s.ErrorRunIDs)
}

func (s *PackageSummary) NumRunningRuns() int {
	return len(s.RunningRunIDs)
}

func (s *PackageSummary) NumPassedTests() int {
	var total int
	for _, tests := range s.PassedTests {
		total += len(tests)
	}
	return total
}

func (s *PackageSummary) PercentPassedTests() float64 {
	return float64(s.NumPassedTests()) / float64(s.NumTotalTests())
}

func (s *PackageSummary) NumFailedTests() int {
	var total int
	for _, tests := range s.FailedTests {
		total += len(tests)
	}
	return total
}

func (s *PackageSummary) PercentFailedTests() float64 {
	return float64(s.NumFailedTests()) / float64(s.NumTotalTests())
}

func (s *PackageSummary) NumSkippedTests() int {
	var total int
	for _, tests := range s.SkippedTests {
		total += len(tests)
	}
	return total
}

func (s *PackageSummary) PercentSkippedTests() float64 {
	return float64(s.NumSkippedTests()) / float64(s.NumTotalTests())
}

func (s *PackageSummary) NumTotalTests() int {
	return s.NumPassedTests() + s.NumFailedTests() + s.NumSkippedTests()
}

// StateEntry is one named value in a package's key-value state. The state
// persists across runs of the package; tester stores the value as given and
// never interprets it.
type StateEntry struct {
	Key       string    `json:"key"`
	Value     string    `json:"value"`
	UpdatedAt time.Time `json:"updated_at"`
}
