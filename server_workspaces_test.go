//go:build !js

package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"example.com/material-reserve/internal/reserve"
)

func TestWorkspaceIsolationAndPersistence(t *testing.T) {
	dir := t.TempDir()
	handler := (&application{storageDir: dir}).routes()
	call := func(workspace, method, path, body, revision string, want int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		request.Header.Set("X-Workspace-ID", workspace)
		request.Header.Set("X-Dataset-Revision", revision)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != want {
			t.Fatalf("%s %s: got %d, want %d\n%s", method, path, response.Code, want, response.Body)
		}
		return response
	}
	state := func(workspace string) workspaceState {
		t.Helper()
		var result workspaceState
		if err := json.Unmarshal(call(workspace, http.MethodGet, "/api/state", "", "", http.StatusOK).Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	const input = `{"stock":{"A":3},"requests":[{"id":"R1","priority":1,"items":{"A":1}}]}`
	const another = `{"stock":{"A":5},"requests":[{"id":"R1","priority":1,"items":{"A":1}}]}`
	call("tab-one", http.MethodPost, "/api/import", input, "", http.StatusOK)
	first := state("tab-one")
	if got := call("tab-two", http.MethodGet, "/api/state", "", "", http.StatusOK).Body.String(); got != "null\n" {
		t.Fatalf("new workspace can see previous data: %s", got)
	}
	call("tab-two", http.MethodPost, "/api/import", another, "", http.StatusOK)
	call("tab-one", http.MethodPost, "/api/import", input, "", http.StatusOK)
	call("tab-one", http.MethodPost, "/api/cancel", `{"id":"R1"}`, first.Revision, http.StatusConflict)
	got := state("tab-one")
	call("tab-one", http.MethodPost, "/api/cancel", `{"id":"R1"}`, got.Revision, http.StatusOK)
	saved := state("tab-one")
	if saved.Requests[0].Status != reserve.Cancelled || state("tab-two").Requests[0].Status != reserve.Reserved {
		t.Fatal("cancellation affected the other workspace")
	}

	handler = (&application{storageDir: dir}).routes()
	if restored := state("tab-one"); !reflect.DeepEqual(restored, saved) {
		t.Fatalf("state changed across restart: %+v", restored)
	}
	report := call("tab-one", http.MethodGet, "/api/export?session=1", "", saved.Revision, http.StatusOK)
	call("tab-three", http.MethodPost, "/api/import", report.Body.String(), "", http.StatusOK)
	if restored := state("tab-three"); !reflect.DeepEqual(restored.Snapshot, saved.Snapshot) {
		t.Fatalf("reimported report differs: %+v", restored)
	}
}
