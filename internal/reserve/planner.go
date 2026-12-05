package reserve

import (
	"errors"
	"maps"
	"slices"
)

type transferChoice struct {
	request, warehouse, material string
}

type RebalanceChange struct {
	Gained []string `json:"gained"`
	Lost   []string `json:"lost"`
}

var ErrNoImprovedPlan = errors.New("Подходящего плана перераспределения больше нет.")

func priorityCounts(requests []RequestView) [lowestPriority]int {
	var counts [lowestPriority]int
	for _, request := range requests {
		if request.Status == Reserved {
			counts[request.Priority-1]++
		}
	}
	return counts
}

func comparePriority(a, b []RequestView) int {
	left, right := priorityCounts(a), priorityCounts(b)
	for i := range left {
		if left[i] != right[i] {
			return left[i] - right[i]
		}
	}
	return 0
}

func betterPlan(a, b []RequestView) bool {
	if order := comparePriority(a, b); order != 0 {
		return order > 0
	}
	for i := range a {
		if a[i].Status != b[i].Status {
			return a[i].Status == Reserved
		}
	}
	return false
}

func (s *Session) candidatePlan(avoid map[transferChoice]bool) []RequestView {
	candidate := s.Clone()
	for i := range candidate.requests {
		request := &candidate.requests[i]
		if request.Status == Reserved {
			request.Status = Waiting
			request.Transfers = nil
		}
	}
	candidate.allocateAvoiding(avoid)
	return candidate.requests
}

func (s *Session) contestedTransfers(plan []RequestView) []transferChoice {
	current := *s
	current.requests = plan
	free, waiting := current.freeStock(), current.waitingByWarehouse()
	needs := make(map[string][]Request)
	for _, request := range plan {
		if request.Status == Waiting {
			available, _ := current.warehouseAvailability(request.Request, free, waiting, nil)
			for code, needed := range request.Items {
				if available[code] < needed {
					needs[code] = append(needs[code], request.Request)
				}
			}
		}
	}
	type candidate struct {
		choice   transferChoice
		priority int
	}
	var contested []candidate
	for _, request := range plan {
		for _, transfer := range request.Transfers {
			for _, waiting := range needs[transfer.Material] {
				_, allowed := s.routeClass(waiting.Warehouse, transfer.From)
				if waiting.Warehouse == transfer.From || allowed {
					choice := transferChoice{request.ID, transfer.From, transfer.Material}
					contested = append(contested, candidate{choice, waiting.Priority})
					break
				}
			}
		}
	}
	slices.SortStableFunc(contested, func(a, b candidate) int { return a.priority - b.priority })
	choices := make([]transferChoice, 0, len(contested))
	for _, entry := range contested {
		choices = append(choices, entry.choice)
	}
	return choices
}

func (s *Session) bestPlan() []RequestView {
	best := s.candidatePlan(nil)
	if !s.transfersEnabled {
		return best
	}
	// Try alternatives only for a source a waiting order can use. Keep the
	// search deterministic and bounded so a large import stays interactive.
	limit := 12
	if len(s.requests) > 200 {
		limit = 6
	}
	excluded := make(map[transferChoice]bool)
	tried := make(map[transferChoice]bool)
	for attempts := 0; attempts < limit; {
		improved := false
		for _, choice := range s.contestedTransfers(best) {
			if excluded[choice] || tried[choice] {
				continue
			}
			attempts++
			tried[choice] = true
			avoid := maps.Clone(excluded)
			avoid[choice] = true
			candidate := s.candidatePlan(avoid)
			if betterPlan(candidate, best) {
				best, excluded = candidate, avoid
				clear(tried)
				improved = true
				break
			}
			if attempts == limit {
				return best
			}
		}
		if !improved {
			break
		}
	}
	return best
}

func (s *Session) rebalancePlan() ([]RequestView, *RebalanceChange) {
	hasWaiting, hasReserved := false, false
	for _, request := range s.requests {
		hasWaiting = hasWaiting || request.Status == Waiting
		hasReserved = hasReserved || request.Status == Reserved
	}
	if !hasWaiting || !hasReserved {
		return nil, nil
	}
	plan := s.bestPlan()
	if comparePriority(plan, s.requests) <= 0 {
		return nil, nil
	}
	change := &RebalanceChange{Gained: []string{}, Lost: []string{}}
	for i, request := range plan {
		if request.Status == s.requests[i].Status {
			continue
		}
		switch request.Status {
		case Reserved:
			change.Gained = append(change.Gained, request.ID)
		case Waiting:
			change.Lost = append(change.Lost, request.ID)
		}
	}
	return plan, change
}

func (s *Session) ApplyRebalance() (*RebalanceChange, error) {
	plan, change := s.rebalancePlan()
	if change == nil {
		return nil, ErrNoImprovedPlan
	}
	s.requests = plan
	s.operations = append(s.operations, Operation{Action: "rebalance"})
	return change, nil
}
