package http

import (
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"net/http"
	"regexp"

	"github.com/digitalocean/tester"
	"github.com/digitalocean/tester/db"
	"github.com/gorilla/mux"
)

const (
	// maxStateValueBytes is the largest value a package may store under one
	// key. State is for small named values, not for data.
	maxStateValueBytes = 64 << 10
	// maxStateBodyBytes bounds the request body: the value plus JSON framing
	// and escaping.
	maxStateBodyBytes = 2*maxStateValueBytes + 1<<10
)

// stateKeyRE is the set of valid state keys. It keeps keys safe to use in a
// URL path and in logs.
var stateKeyRE = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,254}$`)

// statePackage returns the package named in the request, or writes a 404.
func (h *APIHandler) statePackage(w http.ResponseWriter, r *http.Request) (string, bool) {
	pkgName := mux.Vars(r)["package_name"]
	if _, ok := h.packages[pkgName]; !ok {
		renderAPIError(w, http.StatusNotFound, fmt.Errorf("package %s not found", pkgName))
		return "", false
	}
	return pkgName, true
}

// stateKey returns the key named in the request, or writes a 400.
func stateKey(w http.ResponseWriter, r *http.Request) (string, bool) {
	key := mux.Vars(r)["key"]
	if !stateKeyRE.MatchString(key) {
		renderAPIError(w, http.StatusBadRequest, fmt.Errorf("invalid state key %q: use 1 to 255 letters, digits, '.', '_', ':' or '-', starting with a letter or digit", key))
		return "", false
	}
	return key, true
}

func (h *APIHandler) listState(w http.ResponseWriter, r *http.Request) {
	pkgName, ok := h.statePackage(w, r)
	if !ok {
		return
	}

	entries, err := h.db.ListState(r.Context(), pkgName)
	if err != nil {
		log.Printf("failed to list state: %s", err)
		renderAPIError(w, http.StatusInternalServerError, err)
		return
	}
	if entries == nil {
		entries = []*tester.StateEntry{}
	}

	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(entries)
}

func (h *APIHandler) getState(w http.ResponseWriter, r *http.Request) {
	pkgName, ok := h.statePackage(w, r)
	if !ok {
		return
	}
	key, ok := stateKey(w, r)
	if !ok {
		return
	}

	entry, err := h.db.GetState(r.Context(), pkgName, key)
	if errors.Is(err, db.ErrNotFound) {
		renderAPIError(w, http.StatusNotFound, fmt.Errorf("state %q not found for package %s", key, pkgName))
		return
	}
	if err != nil {
		log.Printf("failed to get state: %s", err)
		renderAPIError(w, http.StatusInternalServerError, err)
		return
	}

	w.WriteHeader(http.StatusOK)
	json.NewEncoder(w).Encode(entry)
}

// setStateRequest is the body of a state PUT.
type setStateRequest struct {
	Value string `json:"value"`
}

func (h *APIHandler) setState(w http.ResponseWriter, r *http.Request) {
	pkgName, ok := h.statePackage(w, r)
	if !ok {
		return
	}
	key, ok := stateKey(w, r)
	if !ok {
		return
	}

	var req setStateRequest
	r.Body = http.MaxBytesReader(w, r.Body, maxStateBodyBytes)
	if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
		renderAPIError(w, http.StatusBadRequest, fmt.Errorf("decoding json: %w", err))
		return
	}
	if len(req.Value) > maxStateValueBytes {
		renderAPIError(w, http.StatusRequestEntityTooLarge, fmt.Errorf("state value is %d bytes; the limit is %d", len(req.Value), maxStateValueBytes))
		return
	}

	if err := h.db.SetState(r.Context(), pkgName, key, req.Value); err != nil {
		log.Printf("failed to set state: %s", err)
		renderAPIError(w, http.StatusInternalServerError, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

func (h *APIHandler) deleteState(w http.ResponseWriter, r *http.Request) {
	pkgName, ok := h.statePackage(w, r)
	if !ok {
		return
	}
	key, ok := stateKey(w, r)
	if !ok {
		return
	}

	if err := h.db.DeleteState(r.Context(), pkgName, key); err != nil {
		log.Printf("failed to delete state: %s", err)
		renderAPIError(w, http.StatusInternalServerError, err)
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
