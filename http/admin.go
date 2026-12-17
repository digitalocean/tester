package http

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"

	"github.com/digitalocean/tester"
	"github.com/digitalocean/tester/scheduler"
	"github.com/gorilla/mux"
)

// RunEnqueuer enqueues a run of a package. *scheduler.Scheduler implements it.
type RunEnqueuer interface {
	Enqueue(ctx context.Context, packageName string, meta tester.RunMeta, args ...string) (*tester.Run, error)
}

type adminHandler struct {
	runner RunEnqueuer
}

// NewAdminHandler returns the operator-only handler:
//
//	POST /admin/packages/{package_name}/runs
//
// It has no authentication of its own and must only be served on a loopback
// listener; see cmd/tester serve --admin-addr.
func NewAdminHandler(runner RunEnqueuer) http.Handler {
	h := &adminHandler{runner: runner}
	r := mux.NewRouter()
	r.HandleFunc("/admin/packages/{package_name}/runs", LogHandlerFunc(h.triggerRun)).Methods(http.MethodPost)
	return r
}

const (
	maxTriggerBody   = 64 << 10
	maxTriggerString = 256
	maxTriggerLabels = 20
)

type triggerRunRequest struct {
	Args        []string          `json:"args"`
	RequestedBy string            `json:"requested_by"`
	Reason      string            `json:"reason"`
	Labels      map[string]string `json:"labels"`
}

// triggerRun enqueues a run of a package now. There is no authentication:
// the listener is loopback only, so reaching it takes shell access to the
// container (doctl apps exec), which DigitalOcean already authenticates and
// audits. requested_by is whatever the caller says it is.
func (h *adminHandler) triggerRun(w http.ResponseWriter, r *http.Request) {
	var req triggerRunRequest
	if r.ContentLength != 0 {
		dec := json.NewDecoder(http.MaxBytesReader(w, r.Body, maxTriggerBody))
		if err := dec.Decode(&req); err != nil {
			renderAPIError(w, http.StatusBadRequest, fmt.Errorf("decoding json: %w", err))
			return
		}
	}
	if len(req.RequestedBy) > maxTriggerString || len(req.Reason) > maxTriggerString {
		renderAPIError(w, http.StatusBadRequest, fmt.Errorf("requested_by and reason are limited to %d characters", maxTriggerString))
		return
	}
	if len(req.Labels) > maxTriggerLabels {
		renderAPIError(w, http.StatusBadRequest, fmt.Errorf("at most %d labels", maxTriggerLabels))
		return
	}
	for k, v := range req.Labels {
		if k == "" || len(k) > maxTriggerString || len(v) > maxTriggerString {
			renderAPIError(w, http.StatusBadRequest, fmt.Errorf("label keys must be non-empty and keys and values limited to %d characters", maxTriggerString))
			return
		}
	}

	name := mux.Vars(r)["package_name"]
	run, err := h.runner.Enqueue(r.Context(), name, tester.RunMeta{
		Trigger:     tester.TriggerAPI,
		RequestedBy: req.RequestedBy,
		Reason:      req.Reason,
		Labels:      req.Labels,
	}, req.Args...)
	switch {
	case errors.Is(err, scheduler.ErrUnknownPackage):
		renderAPIError(w, http.StatusNotFound, err)
		return
	case errors.Is(err, scheduler.ErrBadRunOptions):
		renderAPIError(w, http.StatusBadRequest, err)
		return
	case err != nil:
		renderAPIError(w, http.StatusInternalServerError, err)
		return
	}

	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(http.StatusAccepted)
	json.NewEncoder(w).Encode(map[string]any{"run_id": run.ID, "package": run.Package, "enqueued_at": run.EnqueuedAt})
}
