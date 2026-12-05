package main

import (
	"bytes"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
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
	wantBefore := reserve.Export{
		FreeStock: reserve.Quantities{"CORD": 2, "ONT": 2, "ADAPTER": 1},
		Requests: []reserve.ExportRequest{
			{ID: "R103", Status: reserve.Reserved, Deficit: reserve.Quantities{}},
			{ID: "R101", Status: reserve.Reserved, Deficit: reserve.Quantities{}},
			{ID: "R102", Status: reserve.Waiting, Deficit: reserve.Quantities{"CORD": 2, "ONT": 2}},
			{ID: "R104", Status: reserve.Reserved, Deficit: reserve.Quantities{}},
		},
	}
	checkExport(t, before, wantBefore)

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
	checkExport(t, after, reserve.Export{
		FreeStock: reserve.Quantities{"CORD": 0, "ONT": 1, "ADAPTER": 0},
		Requests: []reserve.ExportRequest{
			{ID: "R103", Status: reserve.Reserved, Deficit: reserve.Quantities{}},
			{ID: "R101", Status: reserve.Cancelled, Deficit: reserve.Quantities{}},
			{ID: "R102", Status: reserve.Reserved, Deficit: reserve.Quantities{}},
			{ID: "R104", Status: reserve.Reserved, Deficit: reserve.Quantities{}},
		},
	})

	call(http.MethodPost, "/api/demo", nil, http.StatusOK)
	again := call(http.MethodGet, "/api/export", nil, http.StatusOK)
	if !bytes.Equal(before.Body.Bytes(), again.Body.Bytes()) {
		t.Fatal("repeated allocation produced different results")
	}
}

func checkExport(t *testing.T, response *httptest.ResponseRecorder, want reserve.Export) {
	t.Helper()
	if response.Header().Get("Content-Disposition") != `attachment; filename="reserve-result.json"` {
		t.Fatal("missing export download header")
	}
	var got reserve.Export
	if err := json.Unmarshal(response.Body.Bytes(), &got); err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(got, want) {
		t.Fatalf("export = %+v, want %+v", got, want)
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
	local := readExport()
	for i, request := range local.Requests {
		wantStatus := reserve.Waiting
		if i == 0 {
			wantStatus = reserve.Reserved
		}
		if request.Status != wantStatus || len(request.Transfers) != 0 {
			t.Fatalf("unexpected local allocation: %+v", local.Requests)
		}
	}
	var recalculated reserve.Snapshot
	if err := json.Unmarshal(call(http.MethodPost, "/api/recalculate", "").Body.Bytes(), &recalculated); err != nil {
		t.Fatal(err)
	}
	if !recalculated.TransfersEnabled {
		t.Fatal("manual recalculation did not enable transfers")
	}
	before := readExport()
	if before.Requests[0].Status != reserve.Reserved || len(before.Requests[0].Transfers) != 0 {
		t.Fatalf("R103 should use only its own stock: %+v", before.Requests[0])
	}
	wantR101 := []reserve.Transfer{transfer("NORTH", "MAIN", "CORD", 2), transfer("NORTH", "MAIN", "ONT", 3)}
	if !reflect.DeepEqual(before.Requests[1].Transfers, wantR101) {
		t.Fatalf("initial R101 transfers = %+v", before.Requests[1].Transfers)
	}
	if before.Requests[2].Status != reserve.Waiting ||
		!reflect.DeepEqual(before.Requests[2].Deficit, reserve.Quantities{"CORD": 2, "ONT": 2}) {
		t.Fatalf("initial R102 = %+v", before.Requests[2])
	}
	wantR104 := []reserve.Transfer{transfer("MAIN", "SOUTH", "ADAPTER", 1)}
	if !reflect.DeepEqual(before.Requests[3].Transfers, wantR104) {
		t.Fatalf("R104 should use its own adapter before the transfer: %+v", before.Requests[3].Transfers)
	}

	call(http.MethodPost, "/api/restore-local", "")
	if restored := readExport(); !reflect.DeepEqual(restored, local) {
		t.Fatalf("restored export = %+v, want %+v", restored, local)
	}
	call(http.MethodPost, "/api/recalculate", "")
	if repeated := readExport(); !reflect.DeepEqual(repeated, before) {
		t.Fatalf("second recalculation = %+v, want %+v", repeated, before)
	}

	call(http.MethodPost, "/api/cancel", `{"id":"R101"}`)
	after := readExport()
	if after.Requests[1].Status != reserve.Cancelled || len(after.Requests[1].Transfers) != 0 {
		t.Fatalf("cancelled R101 = %+v", after.Requests[1])
	}
	wantR102 := []reserve.Transfer{
		transfer("NORTH", "MAIN", "ADAPTER", 1),
		transfer("NORTH", "MAIN", "CORD", 3), transfer("SOUTH", "MAIN", "CORD", 1),
		transfer("NORTH", "MAIN", "ONT", 3), transfer("SOUTH", "MAIN", "ONT", 1),
	}
	if after.Requests[2].Status != reserve.Reserved || !reflect.DeepEqual(after.Requests[2].Transfers, wantR102) {
		t.Fatalf("reallocated R102 = %+v", after.Requests[2])
	}
	if !reflect.DeepEqual(before.Requests[3], after.Requests[3]) {
		t.Fatalf("R104 changed: before %+v, after %+v", before.Requests[3], after.Requests[3])
	}
	wantStock := reserve.Quantities{"ADAPTER": 0, "CORD": 0, "ONT": 1}
	if !reflect.DeepEqual(after.FreeStock, wantStock) || !reflect.DeepEqual(after.Warehouses["SOUTH"], wantStock) {
		t.Fatalf("final free stock = %+v; warehouses = %+v", after.FreeStock, after.Warehouses)
	}
}
