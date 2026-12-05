package reserve

import (
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"slices"
	"strings"
)

const warehouseClassesField = "warehouse_classes"

type warehouseLink struct {
	warehouse string
	class     int
}

type warehouseSupply struct {
	warehouse string
	available Quantities
}

type warehousePair [2]string

func routePair(from, to string) warehousePair {
	if from > to {
		return warehousePair{to, from}
	}
	return warehousePair{from, to}
}

func validateBlockedRoutes(data input) (map[warehousePair]bool, error) {
	const field = "blocked_routes"
	if data.Warehouses == nil {
		if data.AllowUnclassifiedTransfers {
			return nil, atPath(errors.New("Поле «allow_unclassified_transfers» используется вместе с «warehouses»."), "allow_unclassified_transfers")
		}
		if data.BlockedRoutes != nil {
			return nil, atPath(errors.New("Поле «blocked_routes» используется вместе с «warehouses»."), field)
		}
	}
	blocked := make(map[warehousePair]bool, len(data.BlockedRoutes))
	for index, pair := range data.BlockedRoutes {
		if len(pair) != 2 || pair[0] == pair[1] {
			return nil, atPath(errors.New("Укажите в «blocked_routes» пару из двух разных складов."), field, index)
		}
		for i, warehouse := range pair {
			if _, exists := data.Warehouses[warehouse]; !exists {
				return nil, atPath(fmt.Errorf("Склада %q из запрещённой пары нет в «warehouses».", warehouse), field, index, i)
			}
		}
		blocked[routePair(pair[0], pair[1])] = true
	}
	return blocked, nil
}

func (s *Session) routeClass(destination, donor string) (int, bool) {
	if s.blockedRoutes[routePair(destination, donor)] {
		return 0, false
	}
	for _, link := range s.links[destination] {
		if link.warehouse == donor {
			return link.class, true
		}
	}
	return 0, s.allowFallback
}

func (s *Session) explainDeficit(request RequestView, free availability) map[string]DeficitReason {
	reasons := make(map[string]DeficitReason, len(request.Deficit))
	reachableStock := make(Quantities, len(request.Deficit))
	reachableFree := make(Quantities, len(request.Deficit))
	for _, warehouse := range s.locations {
		if warehouse != request.Warehouse {
			if !s.transfersEnabled {
				continue
			}
			if _, allowed := s.routeClass(request.Warehouse, warehouse); !allowed {
				continue
			}
		}
		for code := range request.Deficit {
			reachableStock[code] += s.warehouses[warehouse][code]
			reachableFree[code] += free.warehouses[warehouse][code]
		}
	}
	for code, deficit := range request.Deficit {
		needed := request.Items[code]
		missing := max(0, needed-s.stock[code])
		fromReachableStock := max(0, needed-reachableStock[code])
		fromReachableFree := max(0, needed-reachableFree[code])
		reasons[code] = DeficitReason{
			Missing: missing, Reserved: fromReachableFree - fromReachableStock,
			Unreachable: fromReachableStock - missing, Protected: deficit - fromReachableFree,
		}
	}
	return reasons
}

func validateWarehouseClasses(data input) (map[string][]warehouseLink, error) {
	if len(data.WarehouseClasses) == 0 {
		return nil, nil
	}
	if data.Warehouses == nil {
		return nil, atPath(errors.New("Поле «warehouse_classes» используется вместе с «warehouses»."), warehouseClassesField)
	}
	var classes map[string]json.RawMessage
	if err := json.Unmarshal(data.WarehouseClasses, &classes); err != nil || classes == nil {
		return nil, atPath(errors.New("В «warehouse_classes» укажите объект со связями складов."), warehouseClassesField)
	}

	adjacent := make(map[string]map[string]int)
	for _, from := range sortedCodes(classes) {
		if _, exists := data.Warehouses[from]; !exists {
			return nil, atPath(fmt.Errorf("Склада %q из «warehouse_classes» нет в «warehouses».", from), warehouseClassesField, from)
		}
		var neighbors map[string]json.RawMessage
		if err := json.Unmarshal(classes[from], &neighbors); err != nil || neighbors == nil {
			return nil, atPath(fmt.Errorf("Связи склада %q должны быть объектом с классами 1 или 2.", from), warehouseClassesField, from)
		}
		for _, to := range sortedCodes(neighbors) {
			path := sourcePath{warehouseClassesField, from, to}
			if _, exists := data.Warehouses[to]; !exists {
				return nil, atPath(fmt.Errorf("Связанный склад %q отсутствует в «warehouses».", to), path...)
			}
			if from == to {
				return nil, atPath(fmt.Errorf("Склад %q не может быть связан с самим собой.", from), path...)
			}
			var class int
			if err := json.Unmarshal(neighbors[to], &class); err != nil || (class != 1 && class != 2) {
				return nil, atPath(fmt.Errorf("У связи складов %q и %q класс должен быть числом 1 или 2.", from, to), path...)
			}
			if previous := adjacent[from][to]; previous != 0 && previous != class {
				return nil, atPath(fmt.Errorf("Для связи складов %q и %q указан разный класс в двух направлениях.", from, to), path...)
			}
			for _, name := range []string{from, to} {
				if adjacent[name] == nil {
					adjacent[name] = make(map[string]int)
				}
			}
			adjacent[from][to] = class
			adjacent[to][from] = class
		}
	}

	links := make(map[string][]warehouseLink, len(adjacent))
	for warehouse, neighbors := range adjacent {
		for other, class := range neighbors {
			links[warehouse] = append(links[warehouse], warehouseLink{warehouse: other, class: class})
		}
		slices.SortFunc(links[warehouse], func(a, b warehouseLink) int {
			if a.class != b.class {
				return a.class - b.class
			}
			return strings.Compare(a.warehouse, b.warehouse)
		})
	}
	return links, nil
}

func (s *Session) waitingByWarehouse() map[string][]*RequestView {
	if !s.transfersEnabled {
		return nil
	}
	waiting := make(map[string][]*RequestView)
	for i := range s.requests {
		request := &s.requests[i]
		if request.Status == Waiting {
			waiting[request.Warehouse] = append(waiting[request.Warehouse], request)
		}
	}
	return waiting
}

func sourceThreshold(priority, class int) int {
	if class == 0 {
		return lowestPriority + 1
	}
	return priority + class
}

func (s *Session) visitSources(destination string, visit func(string, int) bool) {
	links := s.links[destination]
	classified := make(map[string]bool, len(links))
	for _, link := range links {
		classified[link.warehouse] = true
		if !s.blockedRoutes[routePair(destination, link.warehouse)] && visit(link.warehouse, link.class) {
			return
		}
	}
	if !s.allowFallback {
		return
	}
	for _, warehouse := range s.locations {
		if warehouse != destination && !classified[warehouse] &&
			!s.blockedRoutes[routePair(destination, warehouse)] && visit(warehouse, 0) {
			return
		}
	}
}

func (s *Session) warehouseAvailability(request Request, free availability, waiting map[string][]*RequestView, avoid map[transferChoice]bool) (Quantities, []warehouseSupply) {
	available := make(Quantities, len(request.Items))
	for code := range request.Items {
		available[code] = free.warehouses[request.Warehouse][code]
	}
	if !s.transfersEnabled || fits(request.Items, available) {
		return available, nil
	}

	var supplies []warehouseSupply
	s.visitSources(request.Warehouse, func(warehouse string, class int) bool {
		stock := free.warehouses[warehouse]
		if len(stock) == 0 {
			return false
		}
		usedIncoming := Warehouses{}
		supply := transferableStock(request.Items, stock, waiting[warehouse], sourceThreshold(request.Priority, class),
			func(local Request, remaining Quantities) bool {
				incoming, complete := s.forecastIncoming(local, remaining, free, waiting, usedIncoming, request)
				if complete {
					for source, items := range incoming {
						if usedIncoming[source] == nil {
							usedIncoming[source] = Quantities{}
						}
						for code, quantity := range items {
							usedIncoming[source][code] += quantity
						}
					}
				}
				return complete
			})
		for code := range supply {
			if avoid[transferChoice{request.ID, warehouse, code}] {
				delete(supply, code)
			}
		}
		if len(supply) == 0 {
			return false
		}
		for code, quantity := range supply {
			available[code] += quantity
		}
		supplies = append(supplies, warehouseSupply{warehouse: warehouse, available: supply})
		return fits(request.Items, available)
	})
	return available, supplies
}

// Forecast only direct supplies and use the basic local calculation at the
// supporting warehouses. Do not promise the same incoming units twice.
func (s *Session) forecastIncoming(request Request, local Quantities, free availability, waiting map[string][]*RequestView, used Warehouses, borrowing Request) (Warehouses, bool) {
	if !fits(request.Items, free.total) {
		return nil, false
	}
	short := Quantities{}
	for code, needed := range request.Items {
		if gap := needed - local[code]; gap > 0 {
			short[code] = gap
		}
	}
	incoming := Warehouses{}
	s.visitSources(request.Warehouse, func(warehouse string, class int) bool {
		stock := free.warehouses[warehouse]
		if len(used[warehouse]) != 0 || warehouse == borrowing.Warehouse {
			stock = maps.Clone(stock)
			subtract(stock, used[warehouse])
		}
		if warehouse == borrowing.Warehouse {
			// A forecast may use the borrower's surplus, but cannot assume
			// that the borrower will give up its own needed materials.
			for code, needed := range borrowing.Items {
				if quantity := min(needed, stock[code]); quantity > 0 {
					stock[code] -= quantity
				}
			}
		}
		supply := transferableStock(short, stock, waiting[warehouse], sourceThreshold(request.Priority, class), nil)
		for code, available := range supply {
			quantity := min(available, short[code])
			if incoming[warehouse] == nil {
				incoming[warehouse] = Quantities{}
			}
			incoming[warehouse][code] = quantity
			short[code] -= quantity
			if short[code] == 0 {
				delete(short, code)
			}
		}
		return len(short) == 0
	})
	return incoming, len(short) == 0
}

func transferableStock(items, stock Quantities, pending []*RequestView, minimumPriority int, canImport func(Request, Quantities) bool) Quantities {
	remaining := stock
	if len(pending) != 0 {
		remaining = maps.Clone(stock)
	}
	transferable := Quantities{}
	// Plan full local reservations in queue order. The route class determines
	// which of these planned reservations may contribute to a transfer.
	for _, local := range pending {
		if local.Status != Waiting {
			continue
		}
		displaceable := local.Priority >= minimumPriority
		if !fits(local.Items, remaining) && (displaceable || canImport == nil || !canImport(local.Request, remaining)) {
			continue
		}
		for code, needed := range local.Items {
			quantity := min(needed, remaining[code])
			if quantity == 0 {
				continue
			}
			remaining[code] -= quantity
			if displaceable && items[code] > 0 {
				transferable[code] += quantity
			}
		}
	}
	for code := range items {
		if surplus := remaining[code]; surplus > 0 {
			transferable[code] += surplus
		}
	}
	return transferable
}
