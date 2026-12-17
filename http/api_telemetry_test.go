package http

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/digitalocean/tester"
	"github.com/digitalocean/tester/db"
	"github.com/digitalocean/tester/telemetry"
	"github.com/digitalocean/tester/telemetry/telemetrytest"
	"github.com/google/uuid"
	"github.com/prometheus/client_golang/prometheus/testutil"
	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

// serveAPI builds an API handler over a mock DB, lets expect set up the
// database calls, and serves one authenticated request synchronously, so
// everything the handler records is visible when it returns.
func serveAPI(t *testing.T, method, path string, body any, expect func(mockDB *db.MockDB)) (*telemetrytest.Recorder, *httptest.ResponseRecorder) {
	t.Helper()
	mockDB := db.NewMockDB(gomock.NewController(t))
	api := NewAPIHandler(mockDB, []*tester.Package{{Name: "pkg"}}, WithAPIKey(testKey))
	if expect != nil {
		expect(mockDB)
	}

	var reqBody io.Reader
	if body != nil {
		encoded, err := json.Marshal(body)
		require.NoError(t, err)
		reqBody = bytes.NewReader(encoded)
	}
	req := httptest.NewRequest(method, path, reqBody)
	addAuth(req)

	rec := telemetrytest.Start(t)
	resp := httptest.NewRecorder()
	api.ServeHTTP(resp, req)
	return rec, resp
}

func TestSubmitTest_RecordsTestMetrics(t *testing.T) {
	started := time.Unix(1_800_000_000, 0).UTC()
	test := &tester.Test{
		ID:      uuid.New(),
		Package: "pkg",
		RunID:   uuid.New(),
		Result: &tester.T{TB: tester.TB{
			Name:       "TestSubmitTest_RecordsTestMetrics",
			StartedAt:  started,
			FinishedAt: started.Add(3 * time.Second),
			State:      tester.TBStatePassed,
		}},
	}

	rec, resp := serveAPI(t, http.MethodPost, "/api/tests", test, func(mockDB *db.MockDB) {
		mockDB.EXPECT().GetRun(gomock.Any(), test.RunID).Return(&tester.Run{Package: "pkg"}, nil)
		mockDB.EXPECT().AddTest(gomock.Any(), gomock.Any()).Return(nil)
	})
	require.Equal(t, http.StatusAccepted, resp.Code)

	attrs := map[string]string{"package": "pkg", "name": test.Result.Name, "state": "passed"}
	duration := rec.Require("tester.test.duration", attrs)
	assert.Equal(t, uint64(1), duration.Count)
	assert.Equal(t, float64(3), duration.Value)
	assert.Equal(t, float64(started.Unix()), rec.Require("tester.test.last_run", attrs).Value)

	// /metrics is still scraped by the dashboards and alert rules that have
	// not moved to the pushed series yet, so the same result must reach the
	// Prometheus registry too.
	assert.Equal(t, float64(started.Unix()),
		testutil.ToFloat64(RunLastMetric.WithLabelValues(test.Result.Name, "passed")))
	assert.Equal(t, 1, testutil.CollectAndCount(RunDurationMetric, "tester_tb_run_duration_s"))
}

func TestClaimRun_RecordsClaimsByResult(t *testing.T) {
	enqueued := time.Now().Add(-10 * time.Minute)
	claimed := &tester.Run{ID: uuid.New(), Package: "pkg", EnqueuedAt: enqueued, StartedAt: enqueued.Add(7 * time.Minute)}

	for _, tc := range []struct {
		name       string
		run        *tester.Run
		err        error
		wantResult string
	}{
		{name: "claimed", run: claimed, wantResult: "claimed"},
		{name: "nothing to claim", err: db.ErrNotFound, wantResult: "empty"},
		{name: "database error", err: errors.New("connection reset"), wantResult: "error"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			rec, _ := serveAPI(t, http.MethodPost, "/api/runs/claim", ClaimRunRequest{}, func(mockDB *db.MockDB) {
				mockDB.EXPECT().ClaimRun(gomock.Any(), testUserAgent, []string{"pkg"}, gomock.Any()).Return(tc.run, tc.err)
			})

			claims := rec.Points("tester.run.claims")
			require.Len(t, claims, 1)
			assert.Equal(t, map[string]string{"result": tc.wantResult}, claims[0].Attrs)
			assert.Equal(t, float64(1), claims[0].Value)

			// Only a claimed run has waited in the queue.
			waits := rec.Points("tester.run.queue_wait")
			if tc.run == nil {
				assert.Empty(t, waits)
				return
			}
			wait := rec.Require("tester.run.queue_wait", map[string]string{"package": "pkg"})
			assert.Equal(t, uint64(1), wait.Count)
			assert.Equal(t, (7 * time.Minute).Seconds(), wait.Value)
		})
	}
}

func TestFinishRun_RecordsRunDurationByResult(t *testing.T) {
	for _, tc := range []struct {
		endpoint   string
		body       any
		wantResult string
	}{
		{endpoint: "complete", wantResult: "completed"},
		{endpoint: "fail", body: "boom", wantResult: "failed"},
	} {
		t.Run(tc.endpoint, func(t *testing.T) {
			run := &tester.Run{ID: uuid.New(), Package: "pkg", StartedAt: time.Now().Add(-2 * time.Minute)}

			rec, resp := serveAPI(t, http.MethodPost, "/api/runs/"+run.ID.String()+"/"+tc.endpoint, tc.body, func(mockDB *db.MockDB) {
				mockDB.EXPECT().GetRun(gomock.Any(), run.ID).Return(run, nil)
				mockDB.EXPECT().CompleteRun(gomock.Any(), run.ID).Return(nil).AnyTimes()
				mockDB.EXPECT().FailRun(gomock.Any(), run.ID, gomock.Any()).Return(nil).AnyTimes()
			})
			require.Equal(t, http.StatusOK, resp.Code)

			durations := rec.Points("tester.run.duration")
			require.Len(t, durations, 1)
			assert.Equal(t, map[string]string{"package": "pkg", "result": tc.wantResult}, durations[0].Attrs)
			assert.Equal(t, uint64(1), durations[0].Count)
			assert.InDelta(t, (2 * time.Minute).Seconds(), durations[0].Value, 5)
		})
	}
}

func TestFinishRun_NothingRecordedWhenTheWriteFails(t *testing.T) {
	run := &tester.Run{ID: uuid.New(), Package: "pkg", StartedAt: time.Now().Add(-time.Minute)}

	rec, resp := serveAPI(t, http.MethodPost, "/api/runs/"+run.ID.String()+"/complete", nil, func(mockDB *db.MockDB) {
		mockDB.EXPECT().GetRun(gomock.Any(), run.ID).Return(run, nil)
		mockDB.EXPECT().CompleteRun(gomock.Any(), run.ID).Return(errors.New("connection reset"))
	})
	require.Equal(t, http.StatusInternalServerError, resp.Code)
	assert.Empty(t, rec.Points("tester.run.duration"))
}

func TestAPI_RecordsRequestDurationByRouteAndStatus(t *testing.T) {
	missing := uuid.New()

	t.Run("status and route template, not the path", func(t *testing.T) {
		rec, resp := serveAPI(t, http.MethodGet, "/api/tests/"+missing.String(), nil, func(mockDB *db.MockDB) {
			mockDB.EXPECT().GetTest(gomock.Any(), missing).Return(nil, db.ErrNotFound)
		})
		require.Equal(t, http.StatusNotFound, resp.Code)

		requests := rec.Points("tester.api.request.duration")
		require.Len(t, requests, 1)
		assert.Equal(t, map[string]string{"method": "GET", "route": "/api/tests/{test_id}", "status": "404"}, requests[0].Attrs)
		assert.Equal(t, uint64(1), requests[0].Count)
	})

	t.Run("requests rejected by auth are counted", func(t *testing.T) {
		mockDB := db.NewMockDB(gomock.NewController(t))
		api := NewAPIHandler(mockDB, nil, WithAPIKey(testKey))
		rec := telemetrytest.Start(t)

		api.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodGet, "/api/tests", nil))

		rec.Require("tester.api.request.duration", map[string]string{"method": "GET", "route": "/api/tests", "status": "401"})
	})

	t.Run("a handler that writes nothing is a 200", func(t *testing.T) {
		rec := telemetrytest.Start(t)
		handler := recordRequests(http.HandlerFunc(func(http.ResponseWriter, *http.Request) {}))

		handler.ServeHTTP(httptest.NewRecorder(), httptest.NewRequest(http.MethodPost, "/anything", nil))

		rec.Require("tester.api.request.duration", map[string]string{"method": "POST", "route": "unmatched", "status": "200"})
	})
}

func TestMetricLabels_FollowThePackage(t *testing.T) {
	require.NoError(t, telemetry.SetPackageLabels([]*tester.Package{
		{Name: "pkg", MetricLabels: map[string]string{"tier": "fast", "region": "ric1"}},
	}))
	t.Cleanup(func() { require.NoError(t, telemetry.SetPackageLabels(nil)) })

	started := time.Unix(1_800_000_000, 0).UTC()
	test := &tester.Test{
		ID:      uuid.New(),
		Package: "pkg",
		RunID:   uuid.New(),
		Result: &tester.T{TB: tester.TB{
			Name:       "TestLabels",
			StartedAt:  started,
			FinishedAt: started.Add(time.Second),
			State:      tester.TBStatePassed,
		}},
	}
	rec, resp := serveAPI(t, http.MethodPost, "/api/tests", test, func(mockDB *db.MockDB) {
		mockDB.EXPECT().GetRun(gomock.Any(), test.RunID).Return(&tester.Run{Package: "pkg"}, nil)
		mockDB.EXPECT().AddTest(gomock.Any(), gomock.Any()).Return(nil)
	})
	require.Equal(t, http.StatusAccepted, resp.Code)

	rec.Require("tester.test.duration", map[string]string{"package": "pkg", "name": "TestLabels", "state": "passed", "tier": "fast", "region": "ric1"})
	rec.Require("tester.test.last_run", map[string]string{"package": "pkg", "name": "TestLabels", "state": "passed", "tier": "fast", "region": "ric1"})
}
