package http

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/digitalocean/tester"
	"github.com/digitalocean/tester/db"
	"github.com/stretchr/testify/require"
	"go.uber.org/mock/gomock"
	"gotest.tools/assert"
)

func doState(t *testing.T, ts *httptest.Server, method, path, body string) *http.Response {
	t.Helper()
	var rdr *strings.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}
	var req *http.Request
	var err error
	if rdr != nil {
		req, err = http.NewRequest(method, ts.URL+path, rdr)
	} else {
		req, err = http.NewRequest(method, ts.URL+path, nil)
	}
	require.NoError(t, err)
	addAuth(req)
	resp, err := ts.Client().Do(req)
	require.NoError(t, err)
	t.Cleanup(func() { resp.Body.Close() })
	return resp
}

func withStatePackage(t *testing.T, fn func(ts *httptest.Server, mockDB *db.MockDB)) {
	withAPIHandler(t, func(ts *httptest.Server, api *APIHandler, mockDB *db.MockDB) {
		api.packages = map[string]*tester.Package{"soak": {Name: "soak"}}
		fn(ts, mockDB)
	})
}

func TestState_Auth(t *testing.T) {
	for _, tc := range []struct{ method, path string }{
		{http.MethodGet, "/api/packages/soak/state"},
		{http.MethodGet, "/api/packages/soak/state/k"},
		{http.MethodPut, "/api/packages/soak/state/k"},
		{http.MethodDelete, "/api/packages/soak/state/k"},
	} {
		t.Run(tc.method+" "+tc.path, func(t *testing.T) {
			assertAPIAuth(t, tc.method, tc.path, nil)
		})
	}
}

func TestState_UnknownPackage(t *testing.T) {
	withStatePackage(t, func(ts *httptest.Server, mockDB *db.MockDB) {
		for _, tc := range []struct{ method, path string }{
			{http.MethodGet, "/api/packages/nope/state"},
			{http.MethodGet, "/api/packages/nope/state/k"},
			{http.MethodPut, "/api/packages/nope/state/k"},
			{http.MethodDelete, "/api/packages/nope/state/k"},
		} {
			resp := doState(t, ts, tc.method, tc.path, `{"value":"v"}`)
			assert.Equal(t, http.StatusNotFound, resp.StatusCode)
		}
	})
}

func TestState_InvalidKey(t *testing.T) {
	withStatePackage(t, func(ts *httptest.Server, mockDB *db.MockDB) {
		for _, key := range []string{".hidden", "-x", "has space", strings.Repeat("k", 256)} {
			resp := doState(t, ts, http.MethodPut, "/api/packages/soak/state/"+key, `{"value":"v"}`)
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode, key)
		}
	})
}

func TestState_Get(t *testing.T) {
	t.Run("found", func(t *testing.T) {
		withStatePackage(t, func(ts *httptest.Server, mockDB *db.MockDB) {
			want := &tester.StateEntry{Key: "paused_at", Value: "10:00", UpdatedAt: time.Date(2026, 12, 23, 10, 0, 0, 0, time.UTC)}
			mockDB.EXPECT().GetState(gomock.Any(), "soak", "paused_at").Return(want, nil)

			resp := doState(t, ts, http.MethodGet, "/api/packages/soak/state/paused_at", "")
			assert.Equal(t, http.StatusOK, resp.StatusCode)

			var got tester.StateEntry
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&got))
			assert.Equal(t, want.Key, got.Key)
			assert.Equal(t, want.Value, got.Value)
			assert.Assert(t, want.UpdatedAt.Equal(got.UpdatedAt))
		})
	})

	t.Run("not found", func(t *testing.T) {
		withStatePackage(t, func(ts *httptest.Server, mockDB *db.MockDB) {
			mockDB.EXPECT().GetState(gomock.Any(), "soak", "k").Return(nil, db.ErrNotFound)
			resp := doState(t, ts, http.MethodGet, "/api/packages/soak/state/k", "")
			assert.Equal(t, http.StatusNotFound, resp.StatusCode)
		})
	})

	t.Run("db error", func(t *testing.T) {
		withStatePackage(t, func(ts *httptest.Server, mockDB *db.MockDB) {
			mockDB.EXPECT().GetState(gomock.Any(), "soak", "k").Return(nil, fmt.Errorf("boom"))
			resp := doState(t, ts, http.MethodGet, "/api/packages/soak/state/k", "")
			assert.Equal(t, http.StatusInternalServerError, resp.StatusCode)
		})
	})
}

func TestState_List(t *testing.T) {
	t.Run("empty is an empty array", func(t *testing.T) {
		withStatePackage(t, func(ts *httptest.Server, mockDB *db.MockDB) {
			mockDB.EXPECT().ListState(gomock.Any(), "soak").Return(nil, nil)
			resp := doState(t, ts, http.MethodGet, "/api/packages/soak/state", "")
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			var buf bytes.Buffer
			_, err := buf.ReadFrom(resp.Body)
			require.NoError(t, err)
			assert.Equal(t, "[]", strings.TrimSpace(buf.String()))
		})
	})

	t.Run("entries", func(t *testing.T) {
		withStatePackage(t, func(ts *httptest.Server, mockDB *db.MockDB) {
			mockDB.EXPECT().ListState(gomock.Any(), "soak").Return([]*tester.StateEntry{{Key: "a", Value: "1"}, {Key: "b", Value: "2"}}, nil)
			resp := doState(t, ts, http.MethodGet, "/api/packages/soak/state", "")
			assert.Equal(t, http.StatusOK, resp.StatusCode)
			var got []tester.StateEntry
			require.NoError(t, json.NewDecoder(resp.Body).Decode(&got))
			assert.Equal(t, 2, len(got))
			assert.Equal(t, "b", got[1].Key)
		})
	})
}

func TestState_Set(t *testing.T) {
	t.Run("ok", func(t *testing.T) {
		withStatePackage(t, func(ts *httptest.Server, mockDB *db.MockDB) {
			mockDB.EXPECT().SetState(gomock.Any(), "soak", "paused_at", "10:00").Return(nil)
			resp := doState(t, ts, http.MethodPut, "/api/packages/soak/state/paused_at", `{"value":"10:00"}`)
			assert.Equal(t, http.StatusNoContent, resp.StatusCode)
		})
	})

	t.Run("bad json", func(t *testing.T) {
		withStatePackage(t, func(ts *httptest.Server, mockDB *db.MockDB) {
			resp := doState(t, ts, http.MethodPut, "/api/packages/soak/state/k", `not json`)
			assert.Equal(t, http.StatusBadRequest, resp.StatusCode)
		})
	})

	t.Run("value too large", func(t *testing.T) {
		withStatePackage(t, func(ts *httptest.Server, mockDB *db.MockDB) {
			body := fmt.Sprintf(`{"value":%q}`, strings.Repeat("x", maxStateValueBytes+1))
			resp := doState(t, ts, http.MethodPut, "/api/packages/soak/state/k", body)
			assert.Equal(t, http.StatusRequestEntityTooLarge, resp.StatusCode)
		})
	})

	t.Run("value at the limit", func(t *testing.T) {
		withStatePackage(t, func(ts *httptest.Server, mockDB *db.MockDB) {
			value := strings.Repeat("x", maxStateValueBytes)
			mockDB.EXPECT().SetState(gomock.Any(), "soak", "k", value).Return(nil)
			resp := doState(t, ts, http.MethodPut, "/api/packages/soak/state/k", fmt.Sprintf(`{"value":%q}`, value))
			assert.Equal(t, http.StatusNoContent, resp.StatusCode)
		})
	})

	t.Run("db error", func(t *testing.T) {
		withStatePackage(t, func(ts *httptest.Server, mockDB *db.MockDB) {
			mockDB.EXPECT().SetState(gomock.Any(), "soak", "k", "v").Return(fmt.Errorf("boom"))
			resp := doState(t, ts, http.MethodPut, "/api/packages/soak/state/k", `{"value":"v"}`)
			assert.Equal(t, http.StatusInternalServerError, resp.StatusCode)
		})
	})
}

func TestState_Delete(t *testing.T) {
	withStatePackage(t, func(ts *httptest.Server, mockDB *db.MockDB) {
		mockDB.EXPECT().DeleteState(gomock.Any(), "soak", "k").Return(nil)
		resp := doState(t, ts, http.MethodDelete, "/api/packages/soak/state/k", "")
		assert.Equal(t, http.StatusNoContent, resp.StatusCode)
	})
}
