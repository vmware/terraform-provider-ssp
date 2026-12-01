// © Broadcom. All Rights Reserved.
// The term "Broadcom" refers to Broadcom Inc. and/or its subsidiaries.

package provider_test

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
)

// lcmConfigMock simulates a singleton /ssp/lcm/<feature>/config endpoint with the
// backend's optimistic locking: a PUT without _revision gets 428 and one with a
// stale _revision gets 412. It also serves /config/status and records every PUT
// body so tests can assert on what the provider sent.
type lcmConfigMock struct {
	*httptest.Server

	mu       sync.Mutex
	revision int
	body     map[string]any
	puts     []map[string]any
}

func newLcmConfigMock(t *testing.T, feature string, initial map[string]any) *lcmConfigMock {
	t.Helper()
	m := &lcmConfigMock{body: initial}
	base := "/ssp/lcm/" + feature + "/config"

	mux := http.NewServeMux()
	mux.HandleFunc("GET "+base, func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		resp := map[string]any{"_revision": m.revision}
		for k, v := range m.body {
			resp[k] = v
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(resp)
	})
	mux.HandleFunc("PUT "+base, func(w http.ResponseWriter, r *http.Request) {
		m.mu.Lock()
		defer m.mu.Unlock()
		var in map[string]any
		_ = json.NewDecoder(r.Body).Decode(&in)
		rev, ok := in["_revision"].(float64)
		if !ok {
			http.Error(w, `{"error_message":"_revision is required"}`, http.StatusPreconditionRequired)
			return
		}
		if int(rev) != m.revision {
			http.Error(w, `{"error_message":"_revision does not match"}`, http.StatusPreconditionFailed)
			return
		}
		delete(in, "_revision")
		m.puts = append(m.puts, in)
		m.body = in
		m.revision++
		w.WriteHeader(http.StatusAccepted)
	})
	mux.HandleFunc("GET "+base+"/status", func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status":  "DEPLOYMENT_REQUIRED",
			"message": "Configuration has been updated but the feature has not been deployed.",
		})
	})

	m.Server = httptest.NewServer(mux)
	t.Cleanup(m.Close)
	return m
}

// lastPut returns the body of the most recent PUT, or nil if there was none.
func (m *lcmConfigMock) lastPut() map[string]any {
	m.mu.Lock()
	defer m.mu.Unlock()
	if len(m.puts) == 0 {
		return nil
	}
	return m.puts[len(m.puts)-1]
}

func (m *lcmConfigMock) putCount() int {
	m.mu.Lock()
	defer m.mu.Unlock()
	return len(m.puts)
}

// bumpRevision simulates an out-of-band change that makes any cached revision stale.
func (m *lcmConfigMock) bumpRevision() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.revision++
}
