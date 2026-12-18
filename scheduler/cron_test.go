package scheduler

import (
	"context"
	"testing"
	"time"

	"github.com/digitalocean/tester"
	"github.com/digitalocean/tester/db"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func mustLoc(t *testing.T, name string) *time.Location {
	t.Helper()
	loc, err := time.LoadLocation(name)
	require.NoError(t, err)
	return loc
}

func TestLatestFire(t *testing.T) {
	la := mustLoc(t, "America/Los_Angeles")
	pkg := &tester.Package{Name: "daily", Schedule: "0 9 * * *", Timezone: "America/Los_Angeles"}
	sched, err := parseSchedule(pkg)
	require.NoError(t, err)

	for _, tc := range []struct {
		name     string
		now      time.Time
		want     time.Time
		wantFire bool
	}{
		{"just after 9am", time.Date(2026, 12, 17, 9, 0, 3, 0, la), time.Date(2026, 12, 17, 9, 0, 0, 0, la), true},
		{"still inside the grace window", time.Date(2026, 12, 17, 9, 59, 0, 0, la), time.Date(2026, 12, 17, 9, 0, 0, 0, la), true},
		{"after the grace window", time.Date(2026, 12, 17, 10, 1, 0, 0, la), time.Time{}, false},
		{"before the first fire of the day", time.Date(2026, 12, 17, 8, 59, 0, 0, la), time.Time{}, false},
		// 09:00 PDT is 16:00 UTC, 09:00 PST is 17:00 UTC.
		{"summer time", time.Date(2026, 7, 1, 16, 0, 1, 0, time.UTC), time.Date(2026, 7, 1, 9, 0, 0, 0, la), true},
		{"winter time", time.Date(2026, 12, 1, 17, 0, 1, 0, time.UTC), time.Date(2026, 12, 1, 9, 0, 0, 0, la), true},
		{"winter time, an hour early", time.Date(2026, 12, 1, 16, 0, 1, 0, time.UTC), time.Time{}, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := latestFire(sched, tc.now, CronGrace)
			assert.Equal(t, tc.wantFire, ok)
			if tc.wantFire {
				assert.True(t, tc.want.Equal(got), "got %s, want %s", got, tc.want)
			}
		})
	}
}

func TestLatestFire_ManyFiresReturnsTheLast(t *testing.T) {
	sched, err := parseSchedule(&tester.Package{Name: "p", Schedule: "*/10 * * * *"})
	require.NoError(t, err)
	now := time.Date(2026, 12, 17, 12, 34, 0, 0, time.UTC)
	got, ok := latestFire(sched, now, CronGrace)
	require.True(t, ok)
	assert.Equal(t, time.Date(2026, 12, 17, 12, 30, 0, 0, time.UTC), got)
}

// Without a timezone the schedule is UTC, whatever zone the time it is checked
// against is in (the library would otherwise read it in that zone).
func TestLatestFire_DefaultsToUTC(t *testing.T) {
	sched, err := parseSchedule(&tester.Package{Name: "daily", Schedule: "0 9 * * *"})
	require.NoError(t, err)

	ny := mustLoc(t, "America/New_York")
	_, ok := latestFire(sched, time.Date(2026, 12, 17, 9, 0, 3, 0, time.UTC), CronGrace)
	assert.True(t, ok, "09:00 UTC fires")
	_, ok = latestFire(sched, time.Date(2026, 12, 17, 4, 0, 3, 0, ny), CronGrace) // 09:00:03 UTC
	assert.True(t, ok, "the same instant in New York still fires")
	_, ok = latestFire(sched, time.Date(2026, 12, 17, 9, 0, 3, 0, ny), CronGrace) // 14:00:03 UTC
	assert.False(t, ok, "09:00 in New York is not 09:00 UTC")
}

func TestParseSchedule_Descriptors(t *testing.T) {
	for _, d := range []string{"@hourly", "@daily", "@midnight", "@weekly", "@monthly", "@yearly"} {
		_, err := parseSchedule(&tester.Package{Name: "p", Schedule: d})
		assert.NoError(t, err, d)
	}
}

func TestValidatePackages(t *testing.T) {
	three, minusOne := 3, -1
	require.NoError(t, ValidatePackages([]*tester.Package{
		{Name: "plain"},
		{Name: "cron", Schedule: "@daily"},
		{Name: "zoned", Schedule: "0 9 * * 2", Timezone: "America/Los_Angeles", RunTimeout: "3h", MaxResets: &three},
	}))

	for name, pkg := range map[string]*tester.Package{
		"bad expression":       {Name: "p", Schedule: "every day"},
		"six fields":           {Name: "p", Schedule: "0 0 9 * * *"},
		"bad timezone":         {Name: "p", Schedule: "0 9 * * *", Timezone: "Mars/Olympus"},
		"timezone alone":       {Name: "p", Timezone: "UTC"},
		"zone inside schedule": {Name: "p", Schedule: "CRON_TZ=UTC 0 9 * * *"},
		"every 30m":            {Name: "p", Schedule: "@every 30m"},
		"every 24h":            {Name: "p", Schedule: "@every 24h"},
		"bad run timeout":      {Name: "p", RunTimeout: "soon"},
		"zero run timeout":     {Name: "p", RunTimeout: "0s"},
		"negative max resets":  {Name: "p", MaxResets: &minusOne},
	} {
		assert.Error(t, ValidatePackages([]*tester.Package{pkg}), name)
	}
}

func TestScheduleRuns_CronPackages(t *testing.T) {
	la := mustLoc(t, "America/Los_Angeles")
	now := time.Date(2026, 12, 17, 9, 0, 3, 0, la)
	due := time.Date(2026, 12, 17, 9, 0, 0, 0, la)

	mockDB := db.NewMockDB(gomock.NewController(t))
	s := NewScheduler(mockDB, []*tester.Package{
		{Name: "daily", Schedule: "0 9 * * *", Timezone: "America/Los_Angeles"},
		{Name: "tuesday", Schedule: "0 9 * * 2", Timezone: "America/Los_Angeles"}, // 12/17/2026 is a Thursday
		{Name: "plain"},
	})
	s.now = func() time.Time { return now }

	// A cron package is offered to the DB with the time it was last due, and
	// never through the run_delay path. One that is not due is not offered.
	mockDB.EXPECT().ScheduleRunAt(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, run *tester.Run, got time.Time) (bool, error) {
			assert.Equal(t, "daily", run.Package)
			assert.True(t, due.Equal(got), "due %s, want %s", got, due)
			assert.Equal(t, tester.RunMeta{Trigger: tester.TriggerSchedule}, run.Meta)
			return true, nil
		})
	mockDB.EXPECT().ScheduleRun(gomock.Any(), gomock.Any(), DefaultRunDelay).
		DoAndReturn(func(_ context.Context, run *tester.Run, _ time.Duration) (bool, error) {
			assert.Equal(t, "plain", run.Package)
			return false, nil
		})

	require.NoError(t, s.scheduleRuns(context.Background()))
}

func TestResetStaleRuns_PerPackageLimits(t *testing.T) {
	zero := 0
	mockDB := db.NewMockDB(gomock.NewController(t))
	s := NewScheduler(mockDB, []*tester.Package{
		{Name: "soak", RunTimeout: "3h"},
		{Name: "strict", MaxResets: &zero},
		{Name: "plain"},
	}, WithRunTimeout(time.Hour), WithMaxResets(2))

	started := time.Now().Add(-2 * time.Hour)
	runs := []*tester.Run{
		{ID: uuid.New(), Package: "soak", StartedAt: started},   // 2h < its 3h timeout: left alone
		{ID: uuid.New(), Package: "strict", StartedAt: started}, // 2h > 1h, and no resets allowed: failed
		{ID: uuid.New(), Package: "plain", StartedAt: started},  // 2h > 1h, resets left: reset
	}
	mockDB.EXPECT().ListPendingRuns(gomock.Any()).Return(runs, nil)
	mockDB.EXPECT().FailRun(gomock.Any(), runs[1].ID, gomock.Any()).Return(nil)
	mockDB.EXPECT().ResetRun(gomock.Any(), runs[2].ID).Return(nil)

	require.NoError(t, s.resetStaleRuns(context.Background()))
}
