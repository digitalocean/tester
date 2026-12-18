package scheduler

import (
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/digitalocean/tester"
	"github.com/robfig/cron/v3"
)

// CronGrace is how late a missed cron fire is still run. If every server was
// down, or the previous run was still going, when a schedule called for a run,
// the run happens as soon as that stops being true, but not if the fire is
// older than this: a daily run that comes 20 hours late is not the daily run.
const CronGrace = time.Hour

// cronParser reads standard five-field cron expressions and the @daily style
// descriptors.
var cronParser = cron.NewParser(cron.Minute | cron.Hour | cron.Dom | cron.Month | cron.Dow | cron.Descriptor)

// parseSchedule returns the parsed cron schedule of pkg, or nil if it has none.
func parseSchedule(pkg *tester.Package) (cron.Schedule, error) {
	if pkg.Schedule == "" {
		if pkg.Timezone != "" {
			return nil, errors.New("timezone is set without a schedule")
		}
		return nil, nil
	}
	spec := strings.TrimSpace(pkg.Schedule)
	if strings.HasPrefix(spec, "CRON_TZ=") || strings.HasPrefix(spec, "TZ=") {
		return nil, errors.New(`put the time zone in "timezone", not in the schedule`)
	}
	// Without a zone the library reads the schedule in the zone of the time it
	// is given, which is the server's local zone, so UTC is set explicitly.
	tz := pkg.Timezone
	if tz == "" {
		tz = "UTC"
	}
	if _, err := time.LoadLocation(tz); err != nil {
		return nil, fmt.Errorf("timezone %q: %w", tz, err)
	}
	spec = "CRON_TZ=" + tz + " " + spec
	sched, err := cronParser.Parse(spec)
	if err != nil {
		return nil, fmt.Errorf("schedule %q: %w", pkg.Schedule, err)
	}
	// "@every 30m" is an interval, not a time on the clock, and latestFire
	// cannot place it. run_delay is the setting for that.
	if _, ok := sched.(*cron.SpecSchedule); !ok {
		return nil, fmt.Errorf("schedule %q: @every is not supported, use run_delay", pkg.Schedule)
	}
	return sched, nil
}

// ValidatePackages checks the scheduling settings of every package, so a typo
// fails when the server starts and not at 9 a.m.
func ValidatePackages(packages []*tester.Package) error {
	var errs []error
	for _, pkg := range packages {
		if _, err := parseSchedule(pkg); err != nil {
			errs = append(errs, fmt.Errorf("package %q: %w", pkg.Name, err))
		}
		if pkg.RunTimeout != "" {
			d, err := time.ParseDuration(pkg.RunTimeout)
			if err != nil || d <= 0 {
				errs = append(errs, fmt.Errorf("package %q: run_timeout %q must be a positive duration such as \"3h\"", pkg.Name, pkg.RunTimeout))
			}
		}
		if pkg.MaxResets != nil && *pkg.MaxResets < 0 {
			errs = append(errs, fmt.Errorf("package %q: max_resets must not be negative", pkg.Name))
		}
	}
	return errors.Join(errs...)
}

// latestFire returns the most recent time in (now-grace, now] at which sched
// calls for a run.
func latestFire(sched cron.Schedule, now time.Time, grace time.Duration) (time.Time, bool) {
	var latest time.Time
	for t := sched.Next(now.Add(-grace)); !t.IsZero() && !t.After(now); t = sched.Next(t) {
		latest = t
	}
	return latest, !latest.IsZero()
}

// limits returns the run timeout and reset limit for runs of pkg: the
// package's own settings where it has them, the scheduler's otherwise.
func (s *Scheduler) limits(pkg string) (timeout time.Duration, maxResets int) {
	timeout, maxResets = s.runTimeout, s.maxResets
	p, ok := s.Packages[pkg]
	if !ok {
		return timeout, maxResets
	}
	if d, err := time.ParseDuration(p.RunTimeout); err == nil && d > 0 {
		timeout = d
	}
	if p.MaxResets != nil && *p.MaxResets >= 0 {
		maxResets = *p.MaxResets
	}
	return timeout, maxResets
}
