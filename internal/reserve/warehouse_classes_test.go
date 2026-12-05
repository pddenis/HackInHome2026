package reserve

import (
	"fmt"
	"reflect"
	"testing"
)

func loadWithTransfers(t *testing.T, data string) *Session {
	t.Helper()
	session := loadTest(t, data)
	session.RecalculateWithTransfers()
	return session
}

func TestWarehouseClassesStartWithLocalAllocation(t *testing.T) {
	s := loadTest(t, `{
		"warehouses": {"DEST": {"Y": 1}, "SOURCE": {"X": 1}},
		"warehouse_classes": {"DEST": {"SOURCE": 1}},
		"requests": [
			{"id": "R1", "priority": 1, "warehouse": "DEST", "items": {"X": 1}},
			{"id": "R2", "priority": 1, "warehouse": "DEST", "items": {"Y": 1}},
			{"id": "R3", "priority": 2, "warehouse": "SOURCE", "items": {"X": 1}}
		]
	}`)
	ids := []string{"R1", "R2", "R3"}
	initial := s.Snapshot()
	checkRequests(t, initial, ids, []Status{Waiting, Reserved, Reserved})
	if initial.TransfersEnabled || !reflect.DeepEqual(initial.Requests[0].Deficit, Quantities{"X": 1}) {
		t.Fatalf("unexpected local allocation: %+v", initial)
	}
	if change, err := s.Cancel("R2"); err != nil || len(change.NewlyReserved) != 0 {
		t.Fatalf("local cancellation: %+v, %v", change, err)
	}
	local := s.Snapshot()
	s.RecalculateWithTransfers()
	after := s.Snapshot()
	checkRequests(t, after, ids, []Status{Reserved, Cancelled, Waiting})
	want := []Transfer{{From: "SOURCE", To: "DEST", Material: "X", Quantity: 1}}
	if !after.TransfersEnabled || !reflect.DeepEqual(after.Requests[0].Transfers, want) ||
		after.Warehouses["DEST"].FreeStock["Y"] != 1 {
		t.Fatalf("unexpected allocation with transfers: %+v", after)
	}
	s.RecalculateWithTransfers()
	if !reflect.DeepEqual(s.Snapshot(), after) {
		t.Fatal("repeated activation changed the allocation")
	}
	s.RestoreLocalCalculation()
	s.RestoreLocalCalculation()
	if !reflect.DeepEqual(s.Snapshot(), local) {
		t.Fatal("returning to local calculation did not restore the previous allocation")
	}
	s.RecalculateWithTransfers()
	if !reflect.DeepEqual(s.Snapshot(), after) {
		t.Fatal("the second calculation with transfers produced a different allocation")
	}
	if _, err := s.Cancel("R1"); err != nil {
		t.Fatal(err)
	}
	s.RestoreLocalCalculation()
	restored := s.Snapshot()
	checkRequests(t, restored, ids, []Status{Cancelled, Cancelled, Reserved})
	if restored.TransfersEnabled || !reflect.DeepEqual(restored.Warehouses, local.Warehouses) {
		t.Fatalf("unexpected local allocation after cancellation: %+v", restored)
	}
}

func TestWarehouseClassesPriorityRules(t *testing.T) {
	for class := 1; class <= 2; class++ {
		for priority := 1; priority <= 3; priority++ {
			for localPriority := 1; localPriority <= 3; localPriority++ {
				t.Run(fmt.Sprintf("%d_%d_%d", class, priority, localPriority), func(t *testing.T) {
					// The link is declared in the reverse direction of the transfer.
					s := loadWithTransfers(t, fmt.Sprintf(`{
						"warehouses": {"DEST": {}, "SOURCE": {"X": 1}},
						"warehouse_classes": {"DEST": {"SOURCE": %d}},
						"requests": [
							{"id": "R1", "priority": %d, "warehouse": "DEST", "items": {"X": 1}},
							{"id": "R2", "priority": %d, "warehouse": "SOURCE", "items": {"X": 1}}
						]
					}`, class, priority, localPriority))
					canTransfer := class == 1 && (priority == 1 && localPriority > 1 || priority == 2 && localPriority == 3) ||
						class == 2 && priority == 1 && localPriority == 3
					for _, request := range s.Snapshot().Requests {
						reserved := (request.ID == "R1") == canTransfer
						if (request.Status == Reserved) != reserved {
							t.Fatalf("unexpected status for %s: %s", request.ID, request.Status)
						}
						if request.ID == "R1" && canTransfer {
							want := []Transfer{{From: "SOURCE", To: "DEST", Material: "X", Quantity: 1}}
							if !reflect.DeepEqual(request.Transfers, want) {
								t.Fatalf("transfers = %+v, want %+v", request.Transfers, want)
							}
						}
					}
				})
			}
		}
	}
}

func TestWarehouseClassesUseDirectFallbackAndSkipPartialReserves(t *testing.T) {
	s := loadWithTransfers(t, `{
		"warehouses": {"A": {"X": 1, "Y": 1}, "B": {"X": 3}, "C": {"Z": 2}, "D": {"W": 3}},
		"warehouse_classes": {"A": {"B": 1}, "B": {"C": 1}},
		"allow_unclassified_transfers": true,
		"requests": [
			{"id": "R1", "priority": 1, "warehouse": "A", "items": {"X": 5, "Y": 1}},
			{"id": "R2", "priority": 1, "warehouse": "A", "items": {"Z": 1}},
			{"id": "R3", "priority": 1, "warehouse": "A", "items": {"W": 1}},
			{"id": "R4", "priority": 3, "warehouse": "B", "items": {"X": 1}},
			{"id": "R5", "priority": 3, "warehouse": "C", "items": {"Z": 1}}
		]
	}`)
	got := s.Snapshot()
	checkRequests(t, got, []string{"R1", "R2", "R3", "R4", "R5"}, []Status{Waiting, Reserved, Reserved, Reserved, Reserved})
	if !reflect.DeepEqual(got.Requests[0].Deficit, Quantities{"X": 2}) || len(got.Requests[0].Transfers) != 0 {
		t.Fatalf("unexpected shortage or transfer: %+v", got.Requests[0])
	}
	for i, transfer := range []Transfer{
		{From: "C", To: "A", Material: "Z", Quantity: 1},
		{From: "D", To: "A", Material: "W", Quantity: 1},
	} {
		if !reflect.DeepEqual(got.Requests[i+1].Transfers, []Transfer{transfer}) {
			t.Fatalf("unexpected fallback transfer: %+v", got.Requests[i+1])
		}
	}
	if got.Warehouses["A"].FreeStock["X"] != 1 || got.Warehouses["A"].FreeStock["Y"] != 1 ||
		got.Warehouses["B"].FreeStock["X"] != 2 ||
		got.Warehouses["C"].FreeStock["Z"] != 0 || got.Warehouses["D"].FreeStock["W"] != 2 {
		t.Fatalf("unexpected free stock: %+v", got.Warehouses)
	}
}

func TestWarehouseClassesUseFallbackOnlyForUncoveredDemand(t *testing.T) {
	s := loadWithTransfers(t, `{
		"warehouses": {
			"MAIN": {"X": 1}, "NEAR": {"X": 2, "Y": 1}, "MID": {"X": 2, "Y": 2},
			"AAA": {"X": 10, "Y": 10}, "UNUSED": {"X": 4}
		},
		"warehouse_classes": {"MAIN": {"NEAR": 1, "MID": 2}},
		"allow_unclassified_transfers": true,
		"requests": [
			{"id": "R1", "priority": 1, "warehouse": "MAIN", "items": {"X": 6, "Y": 1}},
			{"id": "R2", "priority": 3, "warehouse": "AAA", "items": {"X": 9}}
		]
	}`)
	got := s.Snapshot()
	checkRequests(t, got, []string{"R1", "R2"}, []Status{Reserved, Reserved})
	want := []Transfer{
		{From: "NEAR", To: "MAIN", Material: "X", Quantity: 2},
		{From: "MID", To: "MAIN", Material: "X", Quantity: 2},
		{From: "AAA", To: "MAIN", Material: "X", Quantity: 1},
		{From: "NEAR", To: "MAIN", Material: "Y", Quantity: 1},
	}
	if !reflect.DeepEqual(got.Requests[0].Transfers, want) ||
		got.Warehouses["AAA"].FreeStock["Y"] != 10 || got.Warehouses["UNUSED"].FreeStock["X"] != 4 {
		t.Fatalf("unexpected fallback allocation: %+v", got)
	}
}

func TestWarehouseClassesFallbackUsesSurplusOnly(t *testing.T) {
	s := loadWithTransfers(t, `{
		"warehouses": {"A": {}, "B": {"X": 3}},
		"allow_unclassified_transfers": true,
		"requests": [
			{"id": "R1", "priority": 1, "warehouse": "A", "items": {"X": 2}},
			{"id": "R2", "priority": 3, "warehouse": "B", "items": {"X": 2}}
		]
	}`)
	got := s.Snapshot()
	checkRequests(t, got, []string{"R1", "R2"}, []Status{Waiting, Reserved})
	if !reflect.DeepEqual(got.Requests[0].Deficit, Quantities{"X": 1}) || got.Warehouses["B"].FreeStock["X"] != 1 {
		t.Fatalf("unexpected allocation without classes: %+v", got)
	}
}

func TestWarehouseClassesSendSurplusAfterLocalDemand(t *testing.T) {
	s := loadWithTransfers(t, `{
		"warehouses": {"DEST": {}, "SOURCE": {"X": 3}, "EXTRA": {"Y": 2}},
		"warehouse_classes": {"DEST": {"SOURCE": 2, "EXTRA": 2}},
		"requests": [
			{"id": "R1", "priority": 3, "warehouse": "DEST", "items": {"X": 1, "Y": 1}},
			{"id": "R2", "priority": 3, "warehouse": "SOURCE", "items": {"X": 2}}
		]
	}`)
	got := s.Snapshot()
	checkRequests(t, got, []string{"R1", "R2"}, []Status{Reserved, Reserved})
	want := []Transfer{
		{From: "SOURCE", To: "DEST", Material: "X", Quantity: 1},
		{From: "EXTRA", To: "DEST", Material: "Y", Quantity: 1},
	}
	if !reflect.DeepEqual(got.Requests[0].Transfers, want) ||
		len(got.Requests[1].Transfers) != 0 || got.Warehouses["EXTRA"].FreeStock["Y"] != 1 {
		t.Fatalf("unexpected surplus routing: %+v", got)
	}
}

func TestWarehouseClassesRevisitWaitingRequestWhenSurplusAppears(t *testing.T) {
	s := loadWithTransfers(t, `{
		"warehouses": {"A": {}, "B": {"X": 1, "Y": 1}, "C": {}, "D": {}},
		"warehouse_classes": {"B": {"A": 2, "C": 1, "D": 1}},
		"requests": [
			{"id": "R1", "priority": 1, "warehouse": "A", "items": {"X": 1}},
			{"id": "R2", "priority": 1, "warehouse": "C", "items": {"Y": 1}},
			{"id": "R3", "priority": 2, "warehouse": "B", "items": {"X": 1, "Y": 1}},
			{"id": "R4", "priority": 3, "warehouse": "D", "items": {"X": 1}}
		]
	}`)
	got := s.Snapshot()
	checkRequests(t, got, []string{"R1", "R2", "R3", "R4"}, []Status{Reserved, Reserved, Waiting, Waiting})
	want := []Transfer{{From: "B", To: "A", Material: "X", Quantity: 1}}
	if !reflect.DeepEqual(got.Requests[0].Transfers, want) || len(got.Requests[2].Transfers) != 0 {
		t.Fatalf("unexpected redistribution: %+v", got.Requests)
	}
}

func TestWarehouseClassesKeepExistingDonorReserves(t *testing.T) {
	s := loadWithTransfers(t, `{
		"warehouses": {"A": {"Y": 1}, "B": {"X": 1}},
		"warehouse_classes": {"B": {"A": 1}},
		"requests": [
			{"id": "R1", "priority": 1, "warehouse": "A", "items": {"Y": 1}},
			{"id": "R2", "priority": 1, "warehouse": "A", "items": {"X": 1, "Y": 1}},
			{"id": "R3", "priority": 3, "warehouse": "B", "items": {"X": 1}}
		]
	}`)
	change, err := s.Cancel("R1")
	if err != nil || len(change.NewlyReserved) != 0 {
		t.Fatalf("cancel R1: %+v, %v", change, err)
	}
	got := s.Snapshot()
	checkRequests(t, got, []string{"R1", "R2", "R3"}, []Status{Cancelled, Waiting, Reserved})
	if !reflect.DeepEqual(got.Requests[1].Deficit, Quantities{"X": 1}) || got.Warehouses["A"].FreeStock["Y"] != 1 {
		t.Fatalf("unexpected reallocation: %+v", got)
	}
}

func TestWarehouseClassesReallocateAfterCancellation(t *testing.T) {
	s := loadWithTransfers(t, `{
		"warehouses": {"A": {}, "B": {"X": 1}, "C": {"Y": 1}},
		"warehouse_classes": {"A": {"B": 1}, "B": {"A": 1}},
		"requests": [
			{"id": "R1", "priority": 1, "warehouse": "A", "items": {"X": 1}},
			{"id": "R2", "priority": 1, "warehouse": "B", "items": {"X": 1}},
			{"id": "R3", "priority": 2, "warehouse": "C", "items": {"Y": 1}},
			{"id": "R4", "priority": 3, "warehouse": "B", "items": {"X": 1}}
		]
	}`)
	before := s.Snapshot()
	checkRequests(t, before, []string{"R1", "R2", "R3", "R4"}, []Status{Waiting, Reserved, Reserved, Waiting})
	change, err := s.Cancel("R2")
	if err != nil || !reflect.DeepEqual(change.NewlyReserved, []string{"R1"}) {
		t.Fatalf("cancel R2: %+v, %v", change, err)
	}
	after := s.Snapshot()
	checkRequests(t, after, []string{"R1", "R2", "R3", "R4"}, []Status{Reserved, Cancelled, Reserved, Waiting})
	if !reflect.DeepEqual(before.Requests[2], after.Requests[2]) || after.Warehouses["B"].FreeStock["X"] != 0 {
		t.Fatalf("unexpected reallocation: %+v", after)
	}
	change, err = s.Cancel("R1")
	if err != nil || !reflect.DeepEqual(change.NewlyReserved, []string{"R4"}) {
		t.Fatalf("cancel R1: %+v, %v", change, err)
	}
}

func TestWarehouseClassesValidateConnections(t *testing.T) {
	for _, test := range []struct {
		classes string
		path    string
	}{
		{`null`, "$.warehouse_classes"},
		{`{"A":[]}`, "$.warehouse_classes.A"},
		{`{"MISSING":{}}`, "$.warehouse_classes.MISSING"},
		{`{"A":{"MISSING":1}}`, "$.warehouse_classes.A.MISSING"},
		{`{"A":{"A":1}}`, "$.warehouse_classes.A.A"},
		{`{"A":{"B":"1"}}`, "$.warehouse_classes.A.B"},
		{`{"A":{"B":3}}`, "$.warehouse_classes.A.B"},
		{`{"A":{"B":1},"B":{"A":2}}`, "$.warehouse_classes.B.A"},
	} {
		t.Run(test.classes, func(t *testing.T) {
			raw := fmt.Sprintf(`{"warehouses":{"A":{},"B":{}},"warehouse_classes":%s,"requests":[]}`, test.classes)
			_, err := Load([]byte(raw))
			location := ImportErrorLocation(err)
			if location == nil || location.Path != test.path {
				t.Fatalf("got %v at %+v, want error at %s", err, location, test.path)
			}
		})
	}
	if _, err := Load([]byte(`{"stock":{},"warehouse_classes":{},"requests":[]}`)); err == nil {
		t.Fatal("warehouse classes accepted with single-warehouse stock")
	}
}
