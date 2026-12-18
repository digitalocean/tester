package http

import (
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/digitalocean/tester"
	"github.com/digitalocean/tester/db"
	"github.com/digitalocean/tester/scheduler"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
)

type fakeEnqueuer struct {
	pkg  string
	meta tester.RunMeta
	args []string
	err  error
}

func (f *fakeEnqueuer) Enqueue(_ context.Context, pkg string, meta tester.RunMeta, args ...string) (*tester.Run, error) {
	f.pkg, f.meta, f.args = pkg, meta, args
	if f.err != nil {
		return nil, f.err
	}
	return &tester.Run{ID: uuid.New(), Package: pkg, EnqueuedAt: time.Now()}, nil
}

func triggerServer(t *testing.T, f *fakeEnqueuer) *httptest.Server {
	ts := httptest.NewServer(NewAdminHandler(f))
	t.Cleanup(ts.Close)
	return ts
}

func postTrigger(t *testing.T, ts *httptest.Server, pkg, body string) *http.Response {
	resp, err := ts.Client().Post(fmt.Sprintf("%s/admin/packages/%s/runs", ts.URL, pkg), "application/json", strings.NewReader(body))
	require.NoError(t, err)
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func TestTriggerRun(t *testing.T) {
	f := &fakeEnqueuer{}
	ts := triggerServer(t, f)

	resp := postTrigger(t, ts, "agents", `{"args":["-region=nyc3"],"requested_by":"mars-admin:alice","reason":"retest","labels":{"team":"acme"}}`)
	require.Equal(t, http.StatusAccepted, resp.StatusCode)
	require.Equal(t, "agents", f.pkg)
	require.Equal(t, []string{"-region=nyc3"}, f.args)
	require.Equal(t, tester.RunMeta{Trigger: tester.TriggerAPI, RequestedBy: "mars-admin:alice", Reason: "retest", Labels: map[string]string{"team": "acme"}}, f.meta)
}

func TestTriggerRun_EmptyBody(t *testing.T) {
	f := &fakeEnqueuer{}
	ts := triggerServer(t, f)
	resp := postTrigger(t, ts, "agents", ``)
	require.Equal(t, http.StatusAccepted, resp.StatusCode)
	require.Equal(t, tester.TriggerAPI, f.meta.Trigger)
}

func TestTriggerRun_Errors(t *testing.T) {
	long := strings.Repeat("x", maxTriggerString+1)
	tests := []struct {
		name string
		body string
		err  error
		want int
	}{
		{"unknown package", `{}`, fmt.Errorf("%w: nope", scheduler.ErrUnknownPackage), http.StatusNotFound},
		{"bad options", `{}`, fmt.Errorf("%w: x", scheduler.ErrBadRunOptions), http.StatusBadRequest},
		{"internal", `{}`, fmt.Errorf("db down"), http.StatusInternalServerError},
		{"bad json", `{`, nil, http.StatusBadRequest},
		{"long reason", `{"reason":"` + long + `"}`, nil, http.StatusBadRequest},
		{"long label", `{"labels":{"a":"` + long + `"}}`, nil, http.StatusBadRequest},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			ts := triggerServer(t, &fakeEnqueuer{err: tc.err})
			require.Equal(t, tc.want, postTrigger(t, ts, "agents", tc.body).StatusCode)
		})
	}
}

func TestAdminHandler_NotOnPublicAPI(t *testing.T) {
	ctrl := gomock.NewController(t)
	ts := httptest.NewServer(NewAPIHandler(db.NewMockDB(ctrl), nil))
	defer ts.Close()
	for _, path := range []string{"/api/packages/agents/runs", "/admin/packages/agents/runs"} {
		resp, err := ts.Client().Post(ts.URL+path, "application/json", strings.NewReader(`{}`))
		require.NoError(t, err)
		resp.Body.Close()
		require.Equal(t, http.StatusNotFound, resp.StatusCode, path)
	}
}
