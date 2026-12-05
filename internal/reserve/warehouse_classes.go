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

func (s *Session) warehouseAvailability(request Request, free availability, waiting map[string][]*RequestView) (Quantities, []warehouseSupply) {
	available := make(Quantities, len(request.Items))
	for code := range request.Items {
		available[code] = free.warehouses[request.Warehouse][code]
	}
	if !s.transfersEnabled || fits(request.Items, available) {
		return available, nil
	}

	var supplies []warehouseSupply
	addSupply := func(warehouse string, minimumPriority int) bool {
		stock := free.warehouses[warehouse]
		if len(stock) == 0 {
			return false
		}
		supply := transferableStock(request.Items, stock, waiting[warehouse], minimumPriority)
		if len(supply) == 0 {
			return false
		}
		for code, quantity := range supply {
			available[code] += quantity
		}
		supplies = append(supplies, warehouseSupply{warehouse: warehouse, available: supply})
		return fits(request.Items, available)
	}

	links := s.links[request.Warehouse]
	classified := make(map[string]bool, len(links))
	for _, link := range links {
		classified[link.warehouse] = true
		if addSupply(link.warehouse, request.Priority+link.class) {
			return available, supplies
		}
	}
	// Sources without a class are a fallback and may only supply surplus.
	for _, warehouse := range s.locations {
		if warehouse != request.Warehouse && !classified[warehouse] && addSupply(warehouse, lowestPriority+1) {
			break
		}
	}
	return available, supplies
}

func transferableStock(items, stock Quantities, pending []*RequestView, minimumPriority int) Quantities {
	remaining := stock
	if len(pending) != 0 {
		remaining = maps.Clone(stock)
	}
	transferable := Quantities{}
	// Plan full local reservations in queue order. The route class determines
	// which of these planned reservations may contribute to a transfer.
	for _, local := range pending {
		if local.Status != Waiting || !fits(local.Items, remaining) {
			continue
		}
		subtract(remaining, local.Items)
		if local.Priority >= minimumPriority {
			for code, quantity := range local.Items {
				if items[code] > 0 {
					transferable[code] += quantity
				}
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
