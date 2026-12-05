package reserve

import (
	"encoding/json"
	"reflect"
	"strings"
	"testing"
)

func TestPlannerTriesAnAlternativeDonor(t *testing.T) {
	s := loadWithTransfers(t, `{
		"warehouses": {"A": {}, "B": {}, "D1": {"X": 1}, "D2": {"X": 1}},
		"warehouse_classes": {"A": {"D1": 1, "D2": 1}, "B": {"D1": 1, "D2": 2}},
		"requests": [
			{"id": "R1", "priority": 1, "warehouse": "A", "items": {"X": 1}},
			{"id": "R2", "priority": 1, "warehouse": "B", "items": {"X": 1}},
			{"id": "R3", "priority": 2, "warehouse": "D2", "items": {"X": 1}}
		]
	}`)
	got := s.Snapshot()
	checkRequests(t, got, []string{"R1", "R2", "R3"}, []Status{Reserved, Reserved, Waiting})
	for i, donor := range []string{"D2", "D1"} {
		if got.Requests[i].Transfers[0].From != donor {
			t.Fatalf("unexpected plan: %+v", got.Requests)
		}
	}
}

func TestPlannerProtectsDonorThatCanCompleteUsingInboundStock(t *testing.T) {
	s := loadWithTransfers(t, `{
		"warehouses": {"A": {}, "B": {"X": 1}, "C": {"Y": 1}},
		"warehouse_classes": {"A": {"B": 2}, "B": {"C": 1}},
		"requests": [
			{"id": "R1", "priority": 1, "warehouse": "A", "items": {"X": 1}},
			{"id": "R2", "priority": 2, "warehouse": "B", "items": {"X": 1, "Y": 1}}
		]
	}`)
	got := s.Snapshot()
	checkRequests(t, got, []string{"R1", "R2"}, []Status{Waiting, Reserved})
	want := []Transfer{{From: "C", To: "B", Material: "Y", Quantity: 1}}
	if !reflect.DeepEqual(got.Requests[1].Transfers, want) ||
		got.Requests[0].DeficitReasons["X"] != (DeficitReason{Reserved: 1}) {
		t.Fatalf("unexpected plan: %+v", got.Requests)
	}
}

func TestDonorCanUseSurplusFromBorrowingWarehouse(t *testing.T) {
	s := loadWithTransfers(t, `{
		"warehouses": {"A": {"Y": 1}, "B": {"X": 1}},
		"warehouse_classes": {"A": {"B": 2}},
		"requests": [
			{"id": "R1", "priority": 1, "warehouse": "A", "items": {"X": 1}},
			{"id": "R2", "priority": 2, "warehouse": "B", "items": {"X": 1, "Y": 1}}
		]
	}`)
	got := s.Snapshot()
	checkRequests(t, got, []string{"R1", "R2"}, []Status{Waiting, Reserved})
	want := []Transfer{{From: "A", To: "B", Material: "Y", Quantity: 1}}
	if !reflect.DeepEqual(got.Requests[1].Transfers, want) {
		t.Fatalf("unexpected plan: %+v", got.Requests)
	}
}

func TestRoutePermissionsAndDeficitReasons(t *testing.T) {
	for _, test := range []struct {
		name, fields string
		status       Status
	}{
		{"missing class", "", Waiting},
		{"explicit fallback", `"allow_unclassified_transfers":true,`, Reserved},
		{"blocked fallback", `"allow_unclassified_transfers":true,"blocked_routes":[["B","A"]],`, Waiting},
		{"blocked classified", `"warehouse_classes":{"A":{"B":1}},"blocked_routes":[["B","A"]],`, Waiting},
	} {
		t.Run(test.name, func(t *testing.T) {
			s := loadWithTransfers(t, `{
				"warehouses":{"A":{},"B":{"X":1}},`+test.fields+`
				"requests":[{"id":"R1","priority":1,"warehouse":"A","items":{"X":1}}]
			}`)
			got := s.Snapshot().Requests[0]
			if got.Status != test.status ||
				test.status == Waiting && got.DeficitReasons["X"] != (DeficitReason{Unreachable: 1}) {
				t.Fatalf("unexpected result: %+v", got)
			}
		})
	}
}

func TestRebalanceRequiresSeparateActionAndPreservesSavedSession(t *testing.T) {
	s := loadWithTransfers(t, `{
		"warehouses": {"A": {"Y": 1}, "B": {"X": 1}},
		"warehouse_classes": {"A": {"B": 1}},
		"requests": [
			{"id": "R1", "priority": 1, "warehouse": "A", "items": {"Y": 1}},
			{"id": "R2", "priority": 1, "warehouse": "A", "items": {"X": 1, "Y": 1}},
			{"id": "R3", "priority": 3, "warehouse": "B", "items": {"X": 1}}
		]
	}`)
	cancelled, err := s.Cancel("R1")
	want := &RebalanceChange{Gained: []string{"R2"}, Lost: []string{"R3"}}
	if err != nil || !reflect.DeepEqual(cancelled.Proposal, want) {
		t.Fatalf("unexpected offer: %+v, %v", cancelled.Proposal, err)
	}
	checkRequests(t, s.Snapshot(), []string{"R1", "R2", "R3"}, []Status{Cancelled, Waiting, Reserved})
	accepted, err := s.ApplyRebalance()
	if err != nil || !reflect.DeepEqual(accepted, want) {
		t.Fatalf("unexpected accepted plan: %+v, %v", accepted, err)
	}
	checkRequests(t, s.Snapshot(), []string{"R1", "R2", "R3"}, []Status{Cancelled, Reserved, Waiting})
	s.RestoreLocalCalculation()
	report, err := json.Marshal(s.ResumableExport())
	if err != nil {
		t.Fatal(err)
	}
	restored, err := LoadDocument(report)
	if err != nil || !reflect.DeepEqual(s.Snapshot(), restored.Snapshot()) {
		t.Fatalf("restoring a report differs from the original session: %v", err)
	}
}

func TestDuplicateKeysAreRejectedWithoutRejectingDistinctCodes(t *testing.T) {
	for _, raw := range []string{
		`{"stock":{"A":3,"A":7},"requests":[]}`,
		`{"stock":{},"Stock":{},"requests":[]}`,
		`{"stock":{"A":3},"requests":[{"id":"A","ID":"B","priority":1,"items":{"A":1}}]}`,
	} {
		_, err := Load([]byte(raw))
		if err == nil || !strings.Contains(err.Error(), "несколько раз") || ImportErrorLocation(err) == nil {
			t.Fatalf("expected a precise duplicate-key error for %s, got %v", raw, err)
		}
	}
	if _, err := Load([]byte(`{"stock":{"A":3,"a":7},"requests":[]}`)); err != nil {
		t.Fatalf("distinct material codes were rejected: %v", err)
	}
}
