// Package reserve implements the rules of the local material reservation workflow.
package reserve

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"reflect"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"
)

const (
	maxRequests    = 500
	maxMaterials   = 100
	maxItems       = 20
	lowestPriority = 3
	// The browser and Go must represent the same integer for every quantity.
	maxQuantity int64 = 9_007_199_254_740_991
)

type Quantities map[string]int64

func (q *Quantities) UnmarshalJSON(raw []byte) error {
	var values map[string]*int64
	if err := json.Unmarshal(raw, &values); err != nil {
		var typeError *json.UnmarshalTypeError
		if errors.As(err, &typeError) && typeError.Type.Kind() != reflect.Map {
			// The decoder omits map keys from type errors. Find the position
			// here only for invalid imports to name the material in the message.
			var quantities map[string]json.RawMessage
			if json.Unmarshal(raw, &quantities) == nil {
				for _, code := range sortedCodes(quantities) {
					if _, err := strconv.ParseInt(string(quantities[code]), 10, 64); err != nil {
						if errors.Is(err, strconv.ErrRange) {
							return quantityProblem(code, fmt.Errorf("Количество материала %q выходит за допустимый диапазон.", code))
						}
						return quantityProblem(code, fmt.Errorf("Количество материала %q должно быть целым числом.", code))
					}
				}
			}
		}
		return err
	}
	if values == nil {
		*q = nil
		return nil
	}
	quantities := make(Quantities, len(values))
	for code, value := range values {
		if value == nil {
			return quantityProblem(code, fmt.Errorf("Количество материала %q должно быть целым числом.", code))
		}
		quantities[code] = *value
	}
	*q = quantities
	return nil
}

type Request struct {
	ID        string     `json:"id"`
	Priority  int        `json:"priority"`
	Items     Quantities `json:"items"`
	Warehouse string     `json:"warehouse,omitempty"`
}

type Warehouses map[string]Quantities

type input struct {
	Stock                      Quantities      `json:"stock"`
	Warehouses                 Warehouses      `json:"warehouses"`
	WarehouseClasses           json.RawMessage `json:"warehouse_classes"`
	AllowUnclassifiedTransfers bool            `json:"allow_unclassified_transfers,omitempty"`
	BlockedRoutes              [][]string      `json:"blocked_routes,omitempty"`
	Requests                   []Request       `json:"requests"`
}

type Status string

const (
	Reserved  Status = "reserved"
	Waiting   Status = "waiting"
	Cancelled Status = "cancelled"
)

type RequestView struct {
	Request
	Status         Status                   `json:"status"`
	Deficit        Quantities               `json:"deficit"`
	DeficitReasons map[string]DeficitReason `json:"deficit_reasons,omitempty"`
	Available      Quantities               `json:"available,omitempty"`
	Transfers      []Transfer               `json:"transfers,omitempty"`
}

type DeficitReason struct {
	Missing     int64 `json:"missing,omitempty"`
	Reserved    int64 `json:"reserved,omitempty"`
	Unreachable int64 `json:"unreachable,omitempty"`
	Protected   int64 `json:"protected,omitempty"`
}

type Transfer struct {
	From     string `json:"from"`
	To       string `json:"to"`
	Material string `json:"material"`
	Quantity int64  `json:"quantity"`
}

type WarehouseView struct {
	Stock     Quantities `json:"stock"`
	FreeStock Quantities `json:"free_stock"`
}

type Snapshot struct {
	Stock            Quantities               `json:"stock"`
	FreeStock        Quantities               `json:"free_stock"`
	Requests         []RequestView            `json:"requests"`
	Warehouses       map[string]WarehouseView `json:"warehouses,omitempty"`
	TransfersEnabled bool                     `json:"transfers_enabled,omitempty"`
}

type ExportRequest struct {
	ID        string     `json:"id"`
	Status    Status     `json:"status"`
	Deficit   Quantities `json:"deficit"`
	Warehouse string     `json:"warehouse,omitempty"`
	Transfers []Transfer `json:"transfers,omitempty"`
}

type Export struct {
	FreeStock  Quantities      `json:"free_stock"`
	Requests   []ExportRequest `json:"requests"`
	Warehouses Warehouses      `json:"warehouses,omitempty"`
}

type Cancellation struct {
	ID            string           `json:"id"`
	NewlyReserved []string         `json:"newly_reserved"`
	Proposal      *RebalanceChange `json:"proposal,omitempty"`
}

var (
	ErrUnknownRequest = errors.New("заявка не найдена")
	ErrNotReserved    = errors.New("отменить можно только действующий резерв")
)

// Session owns one working dataset. Callers must serialize mutations.
type Session struct {
	inputJSON        json.RawMessage
	operations       []Operation
	stock            Quantities
	warehouses       Warehouses
	locations        []string
	links            map[string][]warehouseLink
	blockedRoutes    map[warehousePair]bool
	allowFallback    bool
	requests         []RequestView
	transfersEnabled bool
	localStatuses    []Status
}

func Load(raw []byte) (*Session, error) {
	if len(raw) > MaxInputBytes {
		return nil, ErrInputTooLarge
	}
	data, err := parse(raw)
	if err != nil {
		return nil, locateImportError(raw, err)
	}
	warehouses, totals, err := validateStock(data)
	if err != nil {
		return nil, locateImportError(raw, err)
	}
	links, err := validateWarehouseClasses(data)
	if err != nil {
		return nil, locateImportError(raw, err)
	}
	blocked, err := validateBlockedRoutes(data)
	if err != nil {
		return nil, locateImportError(raw, err)
	}
	if err := validateRequests(data, totals); err != nil {
		return nil, locateImportError(raw, err)
	}
	slices.SortFunc(data.Requests, compareRequests)
	var compact bytes.Buffer
	if err := json.Compact(&compact, bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})); err != nil {
		return nil, err
	}
	session := &Session{
		inputJSON: compact.Bytes(),
		stock:     totals, warehouses: warehouses, locations: sortedCodes(warehouses), links: links,
		blockedRoutes: blocked, allowFallback: data.AllowUnclassifiedTransfers,
		requests: make([]RequestView, 0, len(data.Requests)),
	}
	for _, request := range data.Requests {
		session.requests = append(session.requests, RequestView{Request: request, Status: Waiting})
	}
	session.allocate()
	return session, nil
}

func parse(raw []byte) (input, error) {
	var data *input
	if !utf8.Valid(raw) {
		return input{}, errors.New("Сохраните файл в кодировке UTF-8.")
	}
	raw = bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	if err := rejectDuplicateKeys(raw); err != nil {
		return input{}, err
	}
	decoder := json.NewDecoder(bytes.NewReader(raw))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&data); err != nil {
		return input{}, describeJSONError(raw, err)
	}
	end := int(decoder.InputOffset())
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		trailing := bytes.TrimLeft(raw[end:], " \t\r\n")
		return input{}, atOffset(errors.New("Файл должен содержать один JSON-объект."), len(raw)-len(trailing))
	}
	if data == nil {
		return input{}, atOffset(errors.New("На верхнем уровне файла должен быть JSON-объект."), tokenStart(raw, 0))
	}
	if data.Requests == nil {
		return input{}, atPath(errors.New("Добавьте поле «requests» с массивом заявок. Если заявок нет, укажите пустой массив []."), "requests")
	}
	return *data, nil
}

func describeJSONError(raw []byte, err error) error {
	var typeError *json.UnmarshalTypeError
	if errors.As(err, &typeError) {
		return describeTypeError(raw, typeError)
	}
	if field, ok := strings.CutPrefix(err.Error(), "json: unknown field "); ok {
		if name, err := strconv.Unquote(field); err == nil {
			return &importProblem{
				error:  fmt.Errorf("Неизвестное поле «%s». Проверьте его название или удалите поле.", name),
				find:   func(value sourceValue) bool { return value.matchesUnknownField(name) },
				useKey: true,
			}
		}
	}
	if errors.Is(err, io.EOF) {
		return errors.New("Файл пуст. Выберите JSON с остатками и заявками.")
	}
	var syntaxError *json.SyntaxError
	if errors.As(err, &syntaxError) {
		return atOffset(errors.New("Ошибка чтения JSON. Проверьте кавычки, запятые и скобки."), int(syntaxError.Offset)-1)
	}
	if errors.Is(err, io.ErrUnexpectedEOF) {
		return atOffset(errors.New("JSON обрывается до конца файла. Проверьте закрывающие кавычки и скобки."), len(raw))
	}
	return err
}

func describeTypeError(raw []byte, typeError *json.UnmarshalTypeError) error {
	field, kind := typeError.Field, typeError.Type.Kind()
	if field == "" {
		return atOffset(errors.New("На верхнем уровне файла должен быть JSON-объект."), tokenStart(raw, 0))
	}
	expected := map[reflect.Kind]string{
		reflect.Int: "целое число", reflect.Int64: "целое число", reflect.String: "строка",
		reflect.Slice: "массив", reflect.Map: "JSON-объект", reflect.Struct: "JSON-объект",
	}[kind]
	var message string
	switch {
	case field == "warehouses":
		message = "В «warehouses» укажите объект, где каждому коду склада соответствует объект с остатками."
	case field == "requests" && kind == reflect.Struct:
		message = "Каждая заявка в массиве «requests» должна быть JSON-объектом."
	case expected == "":
		message = fmt.Sprintf("Проверьте тип значения в поле «%s».", field)
	default:
		message = fmt.Sprintf("Ожидаемый тип поля «%s» — %s.", field, expected)
	}
	return &importProblem{
		error: errors.New(message),
		find:  func(value sourceValue) bool { return value.matchesType(field, kind) },
	}
}

func quantityProblem(code string, err error) error {
	return &importProblem{
		error: err,
		find:  func(value sourceValue) bool { return value.matchesQuantity(code) },
	}
}

func validateStock(data input) (Warehouses, Quantities, error) {
	if data.Stock == nil && data.Warehouses == nil {
		return nil, nil, errors.New("Добавьте «stock» для остатков одного склада или «warehouses» для нескольких складов.")
	}
	if data.Stock != nil && data.Warehouses != nil {
		return nil, nil, atPath(errors.New("В файле одновременно указаны «stock» и «warehouses». Оставьте одно из этих полей."), "warehouses")
	}
	stockSection := "warehouses"
	warehouses := data.Warehouses
	if data.Stock != nil {
		stockSection = "stock"
		warehouses = Warehouses{"": data.Stock}
	} else if len(warehouses) == 0 {
		return nil, nil, atPath(errors.New("Добавьте хотя бы один склад в «warehouses»."), "warehouses")
	}

	totals := Quantities{}
	for _, warehouse := range sortedCodes(warehouses) {
		stock := warehouses[warehouse]
		path := sourcePath{stockSection}
		if data.Warehouses != nil {
			path = append(path, warehouse)
			if !validLabel(warehouse) {
				return nil, nil, atPath(fmt.Errorf("Код склада %q должен быть непустым и без пробелов по краям.", warehouse), path...)
			}
		}
		if stock == nil {
			return nil, nil, atPath(fmt.Errorf("У склада %q должен быть объект с остатками. Для пустого склада укажите {}.", warehouse), path...)
		}
		for _, code := range sortedCodes(stock) {
			quantity := stock[code]
			if !validLabel(code) {
				return nil, nil, atPath(fmt.Errorf("Код материала %q должен быть непустым и без пробелов по краям.", code), append(path, code)...)
			}
			if quantity < 0 {
				return nil, nil, atPath(fmt.Errorf("Остаток материала %q должен быть неотрицательным. Указано %d.", code, quantity), append(path, code)...)
			}
			if quantity > maxQuantity-totals[code] {
				return nil, nil, atPath(fmt.Errorf("Суммарный остаток материала %q превышает %d.", code, maxQuantity), append(path, code)...)
			}
			totals[code] += quantity
		}
	}
	if len(totals) > maxMaterials {
		return nil, nil, atPath(fmt.Errorf("Допустимо до %d разных материалов. В файле указано %d.", maxMaterials, len(totals)), stockSection)
	}
	return warehouses, totals, nil
}

func validateRequests(data input, totals Quantities) error {
	if len(data.Requests) > maxRequests {
		return atPath(fmt.Errorf("Допустимо до %d заявок. В файле указано %d.", maxRequests, len(data.Requests)), "requests", maxRequests)
	}
	ids := make(map[string]bool, len(data.Requests))
	for index, request := range data.Requests {
		if !validLabel(request.ID) || request.ID == "." || request.ID == ".." {
			return atPath(fmt.Errorf("Заявка на позиции %d. Укажите непустой номер в поле «id», без пробелов по краям. Значения «.» и «..» недопустимы.", index+1), "requests", index, "id")
		}
		if ids[request.ID] {
			return atPath(fmt.Errorf("Номер заявки %q встречается несколько раз.", request.ID), "requests", index, "id")
		}
		ids[request.ID] = true
		if request.Priority < 1 || request.Priority > lowestPriority {
			return atPath(fmt.Errorf("У заявки %q приоритет в поле «priority» должен быть 1, 2 или 3.", request.ID), "requests", index, "priority")
		}
		if len(request.Items) == 0 || len(request.Items) > maxItems {
			return atPath(fmt.Errorf("У заявки %q ожидается от 1 до %d позиций в «items». Указано %d.", request.ID, maxItems, len(request.Items)), "requests", index, "items")
		}
		if data.Warehouses != nil {
			if request.Warehouse == "" {
				return atPath(fmt.Errorf("Укажите склад назначения в поле «warehouse» заявки %q.", request.ID), "requests", index, "warehouse")
			}
			if _, exists := data.Warehouses[request.Warehouse]; !exists {
				return atPath(fmt.Errorf("У заявки %q указан склад %q, которого нет в «warehouses».", request.ID, request.Warehouse), "requests", index, "warehouse")
			}
		} else if request.Warehouse != "" {
			return atPath(fmt.Errorf("Уберите поле «warehouse» из заявки %q. Оно используется в файлах с «warehouses».", request.ID), "requests", index, "warehouse")
		}
		for _, code := range sortedCodes(request.Items) {
			quantity := request.Items[code]
			if _, exists := totals[code]; !exists {
				return atPath(fmt.Errorf("Материал %q из заявки %q отсутствует на складах. Проверьте код или добавьте материал в остатки.", code, request.ID), "requests", index, "items", code)
			}
			if quantity <= 0 || quantity > maxQuantity {
				return atPath(fmt.Errorf("Количество материала %q в заявке %q должно быть целым числом от 1 до %d. Указано %d.", code, request.ID, maxQuantity, quantity), "requests", index, "items", code)
			}
		}
	}
	return nil
}

func validLabel(value string) bool {
	return value != "" && strings.TrimSpace(value) == value
}

func sortedCodes[V any](values map[string]V) []string {
	codes := make([]string, 0, len(values))
	for code := range values {
		codes = append(codes, code)
	}
	slices.Sort(codes)
	return codes
}

func compareRequests(a, b Request) int {
	if a.Priority != b.Priority {
		return a.Priority - b.Priority
	}
	// IDs with the same prefix compare by their trailing number. Textual
	// comparison breaks ties between spellings such as R02 and R2.
	aPrefix, aNumber := splitNumber(a.ID)
	bPrefix, bNumber := splitNumber(b.ID)
	if order := strings.Compare(aPrefix, bPrefix); order != 0 {
		return order
	}
	if len(aNumber) != len(bNumber) {
		return len(aNumber) - len(bNumber)
	}
	if order := strings.Compare(aNumber, bNumber); order != 0 {
		return order
	}
	return strings.Compare(a.ID, b.ID)
}

func splitNumber(id string) (string, string) {
	start := len(id)
	for start > 0 && id[start-1] >= '0' && id[start-1] <= '9' {
		start--
	}
	return id[:start], strings.TrimLeft(id[start:], "0")
}

type availability struct {
	total      Quantities
	warehouses Warehouses
}

func (s *Session) freeStock() availability {
	free := availability{total: maps.Clone(s.stock), warehouses: make(Warehouses, len(s.warehouses))}
	for name, stock := range s.warehouses {
		free.warehouses[name] = maps.Clone(stock)
	}
	for _, request := range s.requests {
		if request.Status != Reserved {
			continue
		}
		localItems := maps.Clone(request.Items)
		for _, transfer := range request.Transfers {
			localItems[transfer.Material] -= transfer.Quantity
			free.warehouses[transfer.From][transfer.Material] -= transfer.Quantity
		}
		subtract(free.warehouses[request.Warehouse], localItems)
		subtract(free.total, request.Items)
	}
	return free
}

func (s *Session) allocate() []string {
	return s.allocateAvoiding(nil)
}

func (s *Session) allocateAvoiding(avoid map[transferChoice]bool) []string {
	free := s.freeStock()
	waiting := s.waitingByWarehouse()
	reserved := []string{}
	for index := 0; index < len(s.requests); {
		request := &s.requests[index]
		index++
		if request.Status != Waiting || !fits(request.Items, free.total) {
			continue
		}
		if !s.transfersEnabled && !fits(request.Items, free.warehouses[request.Warehouse]) {
			continue
		}
		var supplies []warehouseSupply
		if s.transfersEnabled {
			available, linkedSupplies := s.warehouseAvailability(request.Request, free, waiting, avoid)
			if !fits(request.Items, available) {
				continue
			}
			supplies = linkedSupplies
		}
		request.Transfers = free.reserve(request.Request, supplies)
		request.Status = Reserved
		reserved = append(reserved, request.ID)
		if len(request.Transfers) != 0 {
			// A displaced local order can free surplus for an earlier request.
			index = 0
		}
	}
	return reserved
}

func fits(items, free Quantities) bool {
	for code, needed := range items {
		if free[code] < needed {
			return false
		}
	}
	return true
}

func subtract(free, items Quantities) {
	for code, quantity := range items {
		if quantity > 0 {
			free[code] -= quantity
		}
	}
}

// reserve draws from the destination first, then from the eligible supplies.
// The caller has already checked that the complete request fits.
func (free availability) reserve(request Request, supplies []warehouseSupply) []Transfer {
	var transfers []Transfer
	local := free.warehouses[request.Warehouse]
	for _, code := range sortedCodes(request.Items) {
		needed := request.Items[code]
		own := min(needed, local[code])
		if own > 0 {
			local[code] -= own
		}
		remaining := needed - own
		for _, supply := range supplies {
			if remaining == 0 {
				break
			}
			quantity := min(remaining, supply.available[code])
			if quantity == 0 {
				continue
			}
			free.warehouses[supply.warehouse][code] -= quantity
			remaining -= quantity
			transfers = append(transfers, Transfer{
				From: supply.warehouse, To: request.Warehouse, Material: code, Quantity: quantity,
			})
		}
		free.total[code] -= needed
	}
	return transfers
}

func (s *Session) Cancel(id string) (Cancellation, error) {
	return s.cancel(id, true)
}

func (s *Session) cancel(id string, preview bool) (Cancellation, error) {
	for index := range s.requests {
		request := &s.requests[index]
		if request.ID != id {
			continue
		}
		if request.Status != Reserved {
			return Cancellation{}, ErrNotReserved
		}
		request.Status = Cancelled
		request.Transfers = nil
		s.operations = append(s.operations, Operation{Action: "cancel", ID: id})
		result := Cancellation{ID: id, NewlyReserved: s.allocate()}
		if preview {
			_, result.Proposal = s.rebalancePlan()
		}
		return result, nil
	}
	return Cancellation{}, ErrUnknownRequest
}

// RecalculateWithTransfers replaces the first, local-only allocation. Subsequent
// cancellations use the transfer rules while preserving the other reserves.
func (s *Session) RecalculateWithTransfers() {
	if s.transfersEnabled || s.locations[0] == "" {
		return
	}
	s.transfersEnabled = true
	s.operations = append(s.operations, Operation{Action: "recalculate"})
	s.localStatuses = make([]Status, len(s.requests))
	for index, request := range s.requests {
		s.localStatuses[index] = request.Status
	}
	s.requests = s.bestPlan()
}

// RestoreLocalCalculation restores the allocation from before transfers and
// applies any cancellations made while transfers were enabled.
func (s *Session) RestoreLocalCalculation() {
	if !s.transfersEnabled {
		return
	}
	s.transfersEnabled = false
	s.operations = append(s.operations, Operation{Action: "restore-local"})
	for index := range s.requests {
		request := &s.requests[index]
		if request.Status != Cancelled {
			request.Status = s.localStatuses[index]
		}
		request.Transfers = nil
	}
	s.localStatuses = nil
	s.allocate()
}

func (s *Session) Snapshot() Snapshot {
	free := s.freeStock()
	waiting := s.waitingByWarehouse()
	multipleWarehouses := s.locations[0] != ""
	requests := make([]RequestView, 0, len(s.requests))
	for _, request := range s.requests {
		request.Items = maps.Clone(request.Items)
		request.Transfers = slices.Clone(request.Transfers)
		request.Deficit = Quantities{}
		if request.Status == Waiting {
			available := free.total
			if multipleWarehouses {
				available, _ = s.warehouseAvailability(request.Request, free, waiting, nil)
				request.Available = available
			}
			for code, needed := range request.Items {
				if short := needed - available[code]; short > 0 {
					request.Deficit[code] = short
				}
			}
			if len(request.Deficit) != 0 {
				request.DeficitReasons = s.explainDeficit(request, free)
			}
		}
		requests = append(requests, request)
	}
	snapshot := Snapshot{Stock: maps.Clone(s.stock), FreeStock: free.total, Requests: requests, TransfersEnabled: s.transfersEnabled}
	if multipleWarehouses {
		snapshot.Warehouses = make(map[string]WarehouseView, len(s.locations))
		for _, name := range s.locations {
			snapshot.Warehouses[name] = WarehouseView{
				Stock: maps.Clone(s.warehouses[name]), FreeStock: free.warehouses[name],
			}
		}
	}
	return snapshot
}

func (s *Session) Export() Export {
	snapshot := s.Snapshot()
	requests := make([]ExportRequest, 0, len(snapshot.Requests))
	for _, request := range snapshot.Requests {
		requests = append(requests, ExportRequest{
			ID: request.ID, Status: request.Status, Deficit: request.Deficit,
			Warehouse: request.Warehouse, Transfers: request.Transfers,
		})
	}
	result := Export{FreeStock: snapshot.FreeStock, Requests: requests}
	if len(snapshot.Warehouses) > 0 {
		result.Warehouses = make(Warehouses, len(snapshot.Warehouses))
		for name, warehouse := range snapshot.Warehouses {
			result.Warehouses[name] = warehouse.FreeStock
		}
	}
	return result
}
