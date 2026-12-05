package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"reflect"
	"testing"

	"example.com/material-reserve/internal/reserve"
)

func TestDemoWorkflow(t *testing.T) {
	handler := (&application{}).routes()
	call := func(method, path string, body []byte, code int) *httptest.ResponseRecorder {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(method, path, bytes.NewReader(body)))
		if response.Code != code {
			t.Fatalf("%s %s: got %d, want %d\n%s", method, path, response.Code, code, response.Body)
		}
		return response
	}
	call(http.MethodGet, "/", nil, http.StatusOK)
	call(http.MethodGet, "/app.js", nil, http.StatusOK)
	call(http.MethodGet, "/api/export", nil, http.StatusConflict)

	data, err := os.ReadFile("demo.json")
	if err != nil {
		t.Fatal(err)
	}
	call(http.MethodPost, "/api/import", data, http.StatusOK)
	before := call(http.MethodGet, "/api/export", nil, http.StatusOK)
	checkReferenceExport(t, before, "expected_before_cancel.json")

	failed := call(http.MethodPost, "/api/import", []byte(`{"stock":{"CORD":-1},"requests":[]}`), http.StatusBadRequest)
	var problem struct {
		Error    string
		Location *reserve.ImportLocation
	}
	if err := json.Unmarshal(failed.Body.Bytes(), &problem); err != nil {
		t.Fatal(err)
	}
	if want := (&reserve.ImportLocation{Path: "$.stock.CORD", Line: 1, Column: 18}); !reflect.DeepEqual(problem.Location, want) ||
		problem.Error == "" {
		t.Fatalf("unexpected import error response: %s", failed.Body)
	}
	preserved := call(http.MethodGet, "/api/export", nil, http.StatusOK)
	if !bytes.Equal(before.Body.Bytes(), preserved.Body.Bytes()) {
		t.Fatal("failed import changed the working dataset")
	}

	response := call(http.MethodPost, "/api/cancel", []byte(`{"id":"R101"}`), http.StatusOK)
	var cancelled struct {
		Change reserve.Cancellation `json:"change"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &cancelled); err != nil {
		t.Fatal(err)
	}
	if want := (reserve.Cancellation{ID: "R101", NewlyReserved: []string{"R102"}}); !reflect.DeepEqual(cancelled.Change, want) {
		t.Fatalf("got %+v, want %+v", cancelled.Change, want)
	}
	call(http.MethodPost, "/api/cancel", []byte(`{"id":"R101"}`), http.StatusConflict)
	after := call(http.MethodGet, "/api/export", nil, http.StatusOK)
	checkReferenceExport(t, after, "expected_after_cancel_R101.json")

	call(http.MethodPost, "/api/demo", nil, http.StatusOK)
	again := call(http.MethodGet, "/api/export", nil, http.StatusOK)
	if !bytes.Equal(before.Body.Bytes(), again.Body.Bytes()) {
		t.Fatal("repeated allocation produced different results")
	}
}

func checkReferenceExport(t *testing.T, response *httptest.ResponseRecorder, filename string) {
	t.Helper()
	if response.Header().Get("Content-Disposition") != `attachment; filename="reserve-result.json"` {
		t.Fatal("missing export download header")
	}
	expected, err := os.ReadFile("testdata/reference/" + filename)
	if err != nil {
		t.Fatal(err)
	}
	// Compare the full wire schema and array order, independent of JSON
	// formatting and object key order.
	var got, want any
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if err := json.Unmarshal(expected, &want); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("export differs from %s\nGot: %s\nWant: %s", filename, response.Body, expected)
	}
}

func TestStateReturnsSourceNameAfterReload(t *testing.T) {
	handler := (&application{}).routes()
	name := "Заявки + склад.json"
	upload := func(filename, data string, status int) {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "/api/import", bytes.NewBufferString(data))
		request.Header.Set("X-Source-Name", url.PathEscape(filename))
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != status {
			t.Fatalf("import status = %d, want %d", response.Code, status)
		}
	}
	upload(name, `{"stock":{"CORD":1},"requests":[{"id":"R1","priority":1,"items":{"CORD":1}}]}`, http.StatusOK)
	upload("Ошибочный.json", `{"stock":{"CORD":-1},"requests":[]}`, http.StatusBadRequest)

	response := httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodPost, "/api/cancel", bytes.NewBufferString(`{"id":"R1"}`)))
	if response.Code != http.StatusOK {
		t.Fatalf("cancel status = %d", response.Code)
	}

	response = httptest.NewRecorder()
	handler.ServeHTTP(response, httptest.NewRequest(http.MethodGet, "/api/state", nil))
	var restored struct {
		reserve.Snapshot
		SourceName string `json:"source_name"`
	}
	if err := json.Unmarshal(response.Body.Bytes(), &restored); err != nil {
		t.Fatal(err)
	}
	if restored.SourceName != name || len(restored.Requests) != 1 || restored.Requests[0].Status != reserve.Cancelled {
		t.Fatalf("unexpected restored state: %+v", restored)
	}
}

func TestEditSourcePreservesCancellationAndRejectsStaleDraft(t *testing.T) {
	handler := (&application{}).routes()
	call := func(method, path, body, revision string, want int) *httptest.ResponseRecorder {
		t.Helper()
		request := httptest.NewRequest(method, path, bytes.NewBufferString(body))
		request.Header.Set("If-Match", revision)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != want {
			t.Fatalf("%s %s: got %d instead of %d: %s", method, path, response.Code, want, response.Body)
		}
		return response
	}
	const requests = `"requests":[{"id":"R1","priority":1,"items":{"A":1}},{"id":"R2","priority":2,"items":{"A":1}}]`
	call(http.MethodPost, "/api/import", `{"stock":{"A":1},`+requests+`}`, "", http.StatusOK)
	call(http.MethodPost, "/api/cancel", `{"id":"R1"}`, "", http.StatusOK)
	var original reserve.Source
	if err := json.Unmarshal(call(http.MethodGet, "/api/source", "", "", http.StatusOK).Body.Bytes(), &original); err != nil {
		t.Fatal(err)
	}
	call(http.MethodPost, "/api/edit", `{"stock":{"A":-1},`+requests+`}`, original.Revision, http.StatusBadRequest)
	response := call(http.MethodPost, "/api/edit", `{"stock":{"A":2,"B":3},`+requests+`}`, original.Revision, http.StatusOK)
	var result reserve.Snapshot
	if err := json.Unmarshal(response.Body.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	if result.Stock["A"] != 2 || result.FreeStock["A"] != 1 || result.FreeStock["B"] != 3 ||
		result.Requests[0].Status != reserve.Cancelled || result.Requests[1].Status != reserve.Reserved {
		t.Fatalf("unexpected edited state: %+v", result)
	}
	call(http.MethodPost, "/api/edit", `{"stock":{"A":1},`+requests+`}`, original.Revision, http.StatusConflict)
}

func TestEditAndSaveAttachedJSON(t *testing.T) {
	filename := filepath.Join(t.TempDir(), "original.json")
	original := []byte(`{"stock":{"A":1},"requests":[]}`)
	if err := os.WriteFile(filename, original, 0600); err != nil {
		t.Fatal(err)
	}
	app := &application{}
	if err := app.openDiskSource(filename); err != nil {
		t.Fatal(err)
	}
	handler := app.routes()
	call := func(endpoint, body, revision string, want int) {
		t.Helper()
		request := httptest.NewRequest(http.MethodPost, "http://127.0.0.1:8080/api/"+endpoint, bytes.NewBufferString(body))
		request.Header.Set("If-Match", revision)
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, request)
		if response.Code != want {
			t.Fatalf("%s: got %d instead of %d: %s", endpoint, response.Code, want, response.Body)
		}
	}
	read := func() []byte {
		t.Helper()
		data, err := os.ReadFile(filename)
		if err != nil {
			t.Fatal(err)
		}
		return data
	}
	call("edit", `{"stock":{"A":7},"requests":[]}`, app.session.Source().Revision, http.StatusOK)
	if !bytes.Equal(read(), original) {
		t.Fatal("applying edits wrote to disk without the save action")
	}
	call("save-source", "", app.session.Source().Revision, http.StatusOK)
	var saved struct{ Stock reserve.Quantities }
	if err := json.Unmarshal(read(), &saved); err != nil || saved.Stock["A"] != 7 {
		t.Fatalf("edited JSON was not written: %+v (%v)", saved, err)
	}
	if err := os.WriteFile(filename, original, 0600); err != nil {
		t.Fatal(err)
	}
	call("save-source", "", app.session.Source().Revision, http.StatusConflict)
	if !bytes.Equal(read(), original) {
		t.Fatal("an external update was overwritten")
	}
}

func TestWarehouseDemoWorkflow(t *testing.T) {
	handler := (&application{}).routes()
	call := func(method, path, body string) *httptest.ResponseRecorder {
		t.Helper()
		response := httptest.NewRecorder()
		handler.ServeHTTP(response, httptest.NewRequest(method, path, bytes.NewBufferString(body)))
		if response.Code != http.StatusOK {
			t.Fatalf("%s %s: %d %s", method, path, response.Code, response.Body)
		}
		return response
	}
	readExport := func() reserve.Export {
		t.Helper()
		var result reserve.Export
		if err := json.Unmarshal(call(http.MethodGet, "/api/export", "").Body.Bytes(), &result); err != nil {
			t.Fatal(err)
		}
		return result
	}
	transfer := func(from, to, material string, quantity int64) reserve.Transfer {
		return reserve.Transfer{From: from, To: to, Material: material, Quantity: quantity}
	}

	call(http.MethodPost, "/api/demo-warehouses", "")
	before := readExport()
	if before.Requests[2].Status != reserve.Reserved || len(before.Requests[2].Transfers) != 0 {
		t.Fatalf("R103 should use only its own stock: %+v", before.Requests[2])
	}
	wantR101 := []reserve.Transfer{transfer("NORTH", "MAIN", "CORD", 2), transfer("NORTH", "MAIN", "ONT", 3)}
	if !reflect.DeepEqual(before.Requests[0].Transfers, wantR101) {
		t.Fatalf("initial R101 transfers = %+v", before.Requests[0].Transfers)
	}
	if before.Requests[1].Status != reserve.Waiting ||
		!reflect.DeepEqual(before.Requests[1].Shortages, reserve.Quantities{"CORD": 2, "ONT": 2}) {
		t.Fatalf("initial R102 = %+v", before.Requests[1])
	}
	wantR104 := []reserve.Transfer{transfer("MAIN", "SOUTH", "ADAPTER", 1)}
	if !reflect.DeepEqual(before.Requests[3].Transfers, wantR104) {
		t.Fatalf("R104 should use its own adapter before the transfer: %+v", before.Requests[3].Transfers)
	}

	call(http.MethodPost, "/api/cancel", `{"id":"R101"}`)
	after := readExport()
	if after.Requests[0].Status != reserve.Cancelled || len(after.Requests[0].Transfers) != 0 {
		t.Fatalf("cancelled R101 = %+v", after.Requests[0])
	}
	wantR102 := []reserve.Transfer{
		transfer("NORTH", "MAIN", "ADAPTER", 1),
		transfer("NORTH", "MAIN", "CORD", 3), transfer("SOUTH", "MAIN", "CORD", 1),
		transfer("NORTH", "MAIN", "ONT", 3), transfer("SOUTH", "MAIN", "ONT", 1),
	}
	if after.Requests[1].Status != reserve.Reserved || !reflect.DeepEqual(after.Requests[1].Transfers, wantR102) {
		t.Fatalf("reallocated R102 = %+v", after.Requests[1])
	}
	if !reflect.DeepEqual(before.Requests[3], after.Requests[3]) {
		t.Fatalf("R104 changed: before %+v, after %+v", before.Requests[3], after.Requests[3])
	}
	wantStock := reserve.Quantities{"ADAPTER": 0, "CORD": 0, "ONT": 1}
	if !reflect.DeepEqual(after.FreeStock, wantStock) || !reflect.DeepEqual(after.Warehouses["SOUTH"], wantStock) {
		t.Fatalf("final free stock = %+v; warehouses = %+v", after.FreeStock, after.Warehouses)
	}
}

func TestPriorityExamplesAcrossTwoWarehouses(t *testing.T) {
	tests := []struct {
		fixture string
		want    reserve.Export
	}{
		{
			fixture: "08-priority-transfer.json",
			want: reserve.Export{
				Requests: []reserve.ExportRequest{
					{ID: "R1", Status: reserve.Reserved, Warehouse: "Склад 1", Shortages: reserve.Quantities{},
						Transfers: []reserve.Transfer{{From: "Склад 2", To: "Склад 1", Material: "A", Quantity: 1}}},
					{ID: "R2", Status: reserve.Waiting, Warehouse: "Склад 2", Shortages: reserve.Quantities{"A": 1}},
				},
				FreeStock: reserve.Quantities{"A": 0},
				Warehouses: reserve.Warehouses{
					"Склад 1": {"A": 0},
					"Склад 2": {"A": 0},
				},
			},
		},
		{
			fixture: "09-priority-insufficient.json",
			want: reserve.Export{
				Requests: []reserve.ExportRequest{
					{ID: "R1", Status: reserve.Waiting, Warehouse: "Склад 1", Shortages: reserve.Quantities{"A": 2}},
					{ID: "R2", Status: reserve.Reserved, Warehouse: "Склад 2", Shortages: reserve.Quantities{}},
				},
				FreeStock: reserve.Quantities{"A": 1},
				Warehouses: reserve.Warehouses{
					"Склад 1": {"A": 1},
					"Склад 2": {"A": 0},
				},
			},
		},
	}
	for _, test := range tests {
		t.Run(test.fixture, func(t *testing.T) {
			data, err := os.ReadFile("testdata/import/valid/" + test.fixture)
			if err != nil {
				t.Fatal(err)
			}
			session, err := reserve.Load(data)
			if err != nil {
				t.Fatal(err)
			}
			if got := session.Export(); !reflect.DeepEqual(got, test.want) {
				t.Fatalf("export = %+v, want %+v", got, test.want)
			}
		})
	}
}
