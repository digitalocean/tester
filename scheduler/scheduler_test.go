package scheduler

import (
	"context"
	"errors"
	"testing"
	"time"

	"github.com/digitalocean/tester"
	"github.com/digitalocean/tester/db"
	"github.com/digitalocean/tester/telemetry/telemetrytest"
	"github.com/google/uuid"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

func TestNewScheduler_Options(t *testing.T) {
	s := NewScheduler(nil, nil)
	assert.Equal(t, DefaultRunDelay, s.RunDelay())
	assert.Equal(t, DefaultRunTimeout, s.RunTimeout())
	assert.Equal(t, DefaultMaxResets, s.MaxResets())

	s = NewScheduler(nil, nil, WithRunDelay(time.Minute), WithRunTimeout(45*time.Minute), WithMaxResets(0))
	assert.Equal(t, time.Minute, s.RunDelay())
	assert.Equal(t, 45*time.Minute, s.RunTimeout())
	assert.Equal(t, 0, s.MaxResets())
}

func TestScheduleRuns(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockDB := db.NewMockDB(ctrl)

	pkgs := []*tester.Package{
		{Name: "fast", RunDelay: 2 * time.Minute, Options: []tester.Option{{Name: "test.timeout", Default: "5m"}}},
		{Name: "slow"},
	}
	s := NewScheduler(mockDB, pkgs, WithRunDelay(10*time.Minute))

	// Each package is offered to the DB exactly once per tick, with the
	// package's own run_delay when set and the scheduler default otherwise.
	// The scheduler never consults ListPendingRuns or keeps local state.
	mockDB.EXPECT().
		ScheduleRun(gomock.Any(), gomock.AssignableToTypeOf(&tester.Run{}), 2*time.Minute).
		DoAndReturn(func(_ context.Context, run *tester.Run, _ time.Duration) (bool, error) {
			assert.Equal(t, "fast", run.Package)
			assert.Equal(t, []string{"-test.timeout=5m"}, run.Args)
			assert.NotEqual(t, uuid.Nil, run.ID)
			assert.False(t, run.EnqueuedAt.IsZero())
			return true, nil
		})
	mockDB.EXPECT().
		ScheduleRun(gomock.Any(), gomock.AssignableToTypeOf(&tester.Run{}), 10*time.Minute).
		DoAndReturn(func(_ context.Context, run *tester.Run, _ time.Duration) (bool, error) {
			assert.Equal(t, "slow", run.Package)
			assert.Empty(t, run.Args)
			return false, nil
		})

	require.NoError(t, s.scheduleRuns(context.Background()))
}

func TestScheduleRuns_ErrorsAreAggregatedNotFatal(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockDB := db.NewMockDB(ctrl)

	pkgs := []*tester.Package{{Name: "a"}, {Name: "b"}}
	s := NewScheduler(mockDB, pkgs)

	boom := errors.New("boom")
	// Both packages are attempted even though one fails.
	mockDB.EXPECT().ScheduleRun(gomock.Any(), gomock.Any(), gomock.Any()).Return(false, boom)
	mockDB.EXPECT().ScheduleRun(gomock.Any(), gomock.Any(), gomock.Any()).Return(true, nil)

	err := s.scheduleRuns(context.Background())
	require.Error(t, err)
	assert.ErrorIs(t, err, boom)
}

func TestResetStaleRuns(t *testing.T) {
	now := time.Now()
	stale := now.Add(-30 * time.Minute)

	runs := []*tester.Run{
		// Not started: ignored.
		{ID: uuid.New(), Package: "queued"},
		// Started recently: ignored.
		{ID: uuid.New(), Package: "fresh", StartedAt: now.Add(-time.Minute)},
		// Stale, under the reset limit: reset.
		{ID: uuid.New(), Package: "stale-first", StartedAt: stale, ResetCount: 0},
		{ID: uuid.New(), Package: "stale-second", StartedAt: stale, ResetCount: 1},
		// Stale, at the reset limit: failed, not reset.
		{ID: uuid.New(), Package: "stale-exhausted", StartedAt: stale, ResetCount: 2, Meta: tester.RunMeta{Runner: "worker-3"}},
	}

	ctrl := gomock.NewController(t)
	mockDB := db.NewMockDB(ctrl)
	s := NewScheduler(mockDB, nil, WithRunTimeout(15*time.Minute), WithMaxResets(2))

	mockDB.EXPECT().ListPendingRuns(gomock.Any()).Return(runs, nil)
	mockDB.EXPECT().ResetRun(gomock.Any(), runs[2].ID).Return(nil)
	mockDB.EXPECT().ResetRun(gomock.Any(), runs[3].ID).Return(nil)
	mockDB.EXPECT().
		FailRun(gomock.Any(), runs[4].ID, gomock.Any()).
		DoAndReturn(func(_ context.Context, _ uuid.UUID, msg string) error {
			assert.Contains(t, msg, "15m0s")
			assert.Contains(t, msg, "3 time(s)")
			assert.Contains(t, msg, `"worker-3"`)
			return nil
		})

	require.NoError(t, s.resetStaleRuns(context.Background()))
}

func TestResetStaleRuns_MaxResetsZeroFailsImmediately(t *testing.T) {
	run := &tester.Run{ID: uuid.New(), Package: "p", StartedAt: time.Now().Add(-time.Hour)}

	ctrl := gomock.NewController(t)
	mockDB := db.NewMockDB(ctrl)
	s := NewScheduler(mockDB, nil, WithMaxResets(0))

	mockDB.EXPECT().ListPendingRuns(gomock.Any()).Return([]*tester.Run{run}, nil)
	mockDB.EXPECT().FailRun(gomock.Any(), run.ID, gomock.Any()).Return(nil)

	require.NoError(t, s.resetStaleRuns(context.Background()))
}

func TestResetStaleRuns_NotFoundIsTolerated(t *testing.T) {
	// Another replica may have reset or completed the run between our list
	// and our reset; that is not an error.
	run := &tester.Run{ID: uuid.New(), Package: "p", StartedAt: time.Now().Add(-time.Hour)}

	ctrl := gomock.NewController(t)
	mockDB := db.NewMockDB(ctrl)
	s := NewScheduler(mockDB, nil)

	mockDB.EXPECT().ListPendingRuns(gomock.Any()).Return([]*tester.Run{run}, nil)
	mockDB.EXPECT().ResetRun(gomock.Any(), run.ID).Return(db.ErrNotFound)

	require.NoError(t, s.resetStaleRuns(context.Background()))
}

func TestScheduleRuns_CountsScheduledRuns(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockDB := db.NewMockDB(ctrl)
	s := NewScheduler(mockDB, []*tester.Package{{Name: "due"}, {Name: "not-due", RunDelay: time.Hour}})
	rec := telemetrytest.Start(t)

	mockDB.EXPECT().ScheduleRun(gomock.Any(), gomock.Any(), DefaultRunDelay).Return(true, nil)
	mockDB.EXPECT().ScheduleRun(gomock.Any(), gomock.Any(), time.Hour).Return(false, nil)

	require.NoError(t, s.scheduleRuns(context.Background()))

	// Only the run the database actually enqueued is counted.
	got := rec.Points("tester.run.scheduled")
	require.Len(t, got, 1)
	assert.Equal(t, map[string]string{"package": "due"}, got[0].Attrs)
	assert.Equal(t, float64(1), got[0].Value)
}

func TestResetStaleRuns_RecordsResetsAndTimeouts(t *testing.T) {
	stale := time.Now().Add(-30 * time.Minute)
	runs := []*tester.Run{
		{ID: uuid.New(), Package: "retried", StartedAt: stale, ResetCount: 0},
		{ID: uuid.New(), Package: "exhausted", StartedAt: stale, ResetCount: 2},
	}

	ctrl := gomock.NewController(t)
	mockDB := db.NewMockDB(ctrl)
	s := NewScheduler(mockDB, nil, WithRunTimeout(15*time.Minute), WithMaxResets(2))
	rec := telemetrytest.Start(t)

	mockDB.EXPECT().ListPendingRuns(gomock.Any()).Return(runs, nil)
	mockDB.EXPECT().ResetRun(gomock.Any(), runs[0].ID).Return(nil)
	mockDB.EXPECT().FailRun(gomock.Any(), runs[1].ID, gomock.Any()).Return(nil)

	require.NoError(t, s.resetStaleRuns(context.Background()))

	assert.Equal(t, float64(1), rec.Require("tester.run.reset", map[string]string{"package": "retried", "result": "reset"}).Value)
	assert.Equal(t, float64(1), rec.Require("tester.run.reset", map[string]string{"package": "exhausted", "result": "failed"}).Value)

	// A run the scheduler fails is a failed run like any other: it must show
	// up in tester.run.duration{result="failed"}, with the time since its last
	// claim, or the "canary is broken" case is missing from the one histogram
	// that counts finished runs. A run that is only reset has not finished.
	durations := rec.Points("tester.run.duration")
	require.Len(t, durations, 1)
	assert.Equal(t, map[string]string{"package": "exhausted", "result": "failed"}, durations[0].Attrs)
	assert.Equal(t, uint64(1), durations[0].Count)
	assert.InDelta(t, (30 * time.Minute).Seconds(), durations[0].Value, 5)
}

func TestResetStaleRuns_FailedWritesAreNotCounted(t *testing.T) {
	run := &tester.Run{ID: uuid.New(), Package: "p", StartedAt: time.Now().Add(-time.Hour)}

	ctrl := gomock.NewController(t)
	mockDB := db.NewMockDB(ctrl)
	s := NewScheduler(mockDB, nil, WithMaxResets(0))
	rec := telemetrytest.Start(t)

	mockDB.EXPECT().ListPendingRuns(gomock.Any()).Return([]*tester.Run{run}, nil)
	mockDB.EXPECT().FailRun(gomock.Any(), run.ID, gomock.Any()).Return(errors.New("connection reset"))

	require.Error(t, s.resetStaleRuns(context.Background()))
	assert.Empty(t, rec.Points("tester.run.reset"))
	assert.Empty(t, rec.Points("tester.run.duration"))
}

func TestTick_CountsTasksByResult(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockDB := db.NewMockDB(ctrl)
	s := NewScheduler(mockDB, []*tester.Package{{Name: "p"}})
	rec := telemetrytest.Start(t)

	// Scheduling works; the two tasks that list pending runs cannot reach
	// the database.
	mockDB.EXPECT().ScheduleRun(gomock.Any(), gomock.Any(), gomock.Any()).Return(false, nil)
	mockDB.EXPECT().ListPendingRuns(gomock.Any()).Return(nil, errors.New("connection reset")).Times(2)

	require.Error(t, s.tick(context.Background()))

	for task, result := range map[string]string{"schedule": "ok", "reset": "error", "cleanup": "error"} {
		p := rec.Require("tester.scheduler.tasks", map[string]string{"task": task, "result": result})
		assert.Equal(t, float64(1), p.Value, task)
	}
	assert.Len(t, rec.Points("tester.scheduler.tasks"), 3)
}

func TestEnqueue_RecordsMeta(t *testing.T) {
	for _, tc := range []struct {
		name string
		call func(s *Scheduler) (*tester.Run, error)
		want tester.RunMeta
	}{
		{
			name: "schedule is a manual run",
			call: func(s *Scheduler) (*tester.Run, error) { return s.Schedule(context.Background(), "pkg") },
			want: tester.RunMeta{Trigger: tester.TriggerManual},
		},
		{
			name: "enqueue keeps what the caller says",
			call: func(s *Scheduler) (*tester.Run, error) {
				return s.Enqueue(context.Background(), "pkg", tester.RunMeta{
					Trigger: "api", RequestedBy: "someone", Reason: "why", Labels: map[string]string{"team": "1"},
				})
			},
			want: tester.RunMeta{Trigger: "api", RequestedBy: "someone", Reason: "why", Labels: map[string]string{"team": "1"}},
		},
		{
			name: "a caller cannot set the runner",
			call: func(s *Scheduler) (*tester.Run, error) {
				return s.Enqueue(context.Background(), "pkg", tester.RunMeta{Runner: "sneaky", Trigger: "api"})
			},
			want: tester.RunMeta{Trigger: "api"},
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			mockDB := db.NewMockDB(gomock.NewController(t))
			s := NewScheduler(mockDB, []*tester.Package{{Name: "pkg"}})

			var stored *tester.Run
			mockDB.EXPECT().EnqueueRun(gomock.Any(), gomock.Any()).DoAndReturn(func(_ context.Context, run *tester.Run) error {
				stored = run
				return nil
			})

			run, err := tc.call(s)
			require.NoError(t, err)
			assert.Equal(t, tc.want, run.Meta)
			assert.Equal(t, tc.want, stored.Meta)
		})
	}
}

func TestScheduleRuns_MarksRunsAsScheduled(t *testing.T) {
	mockDB := db.NewMockDB(gomock.NewController(t))
	s := NewScheduler(mockDB, []*tester.Package{{Name: "pkg"}})

	mockDB.EXPECT().ScheduleRun(gomock.Any(), gomock.Any(), gomock.Any()).
		DoAndReturn(func(_ context.Context, run *tester.Run, _ time.Duration) (bool, error) {
			assert.Equal(t, tester.RunMeta{Trigger: tester.TriggerSchedule}, run.Meta)
			return true, nil
		})

	require.NoError(t, s.scheduleRuns(context.Background()))
}

func TestDeleteOldRuns(t *testing.T) {
	ctrl := gomock.NewController(t)
	mockDB := db.NewMockDB(ctrl)
	s := NewScheduler(mockDB, nil, WithRetention(24*time.Hour))

	mockDB.EXPECT().
		DeleteRunsFinishedBefore(gomock.Any(), gomock.Any(), retentionBatch).
		DoAndReturn(func(_ context.Context, cutoff time.Time, _ int) (int, error) {
			assert.True(t, time.Since(cutoff) > 23*time.Hour && time.Since(cutoff) < 25*time.Hour)
			return 3, nil
		})
	require.NoError(t, s.deleteOldRuns(context.Background()))

	mockDB.EXPECT().DeleteRunsFinishedBefore(gomock.Any(), gomock.Any(), retentionBatch).Return(0, errors.New("boom"))
	require.ErrorContains(t, s.deleteOldRuns(context.Background()), "boom")
}
