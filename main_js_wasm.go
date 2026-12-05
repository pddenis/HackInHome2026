package main

import (
	_ "embed"
	"encoding/json"
	"errors"
	"syscall/js"

	"example.com/material-reserve/internal/reserve"
)

//go:embed demo.json
var demo []byte

//go:embed examples/demo-warehouses.json
var warehouseDemo []byte

//go:embed examples/demo-warehouse-classes.json
var warehouseClassesDemo []byte

func main() {
	var session *reserve.Session
	handler := js.FuncOf(func(_ js.Value, args []js.Value) any {
		var data any
		var err error
		action := args[0].String()
		switch action {
		case "state":
			if session != nil {
				data = session.Snapshot()
			}
		case "demo", "demo-warehouses", "demo-warehouse-classes", "import", "restore":
			source, file := action, args[1]
			operations := js.Undefined()
			if action == "restore" {
				record := args[1]
				source, file = record.Get("source").String(), record.Get("file")
				operations = record.Get("operations")
			}
			var next *reserve.Session
			next, err = loadSession(source, file, operations)
			if err == nil {
				session = next
				data = session.Snapshot()
			}
		case "recalculate", "restore-local":
			if session == nil {
				return reply(nil, errors.New("Сначала загрузите набор."))
			}
			if action == "restore-local" {
				session.RestoreLocalCalculation()
			} else {
				session.RecalculateWithTransfers()
			}
			data = session.Snapshot()
		case "cancel":
			if session == nil {
				return reply(nil, errors.New("Сначала загрузите набор."))
			}
			var change reserve.Cancellation
			change, err = session.Cancel(args[1].String())
			if err == nil {
				data = map[string]any{"state": session.Snapshot(), "change": change}
			}
		case "rebalance":
			if session == nil {
				return reply(nil, errors.New("Сначала загрузите набор."))
			}
			var change *reserve.RebalanceChange
			change, err = session.ApplyRebalance()
			if err == nil {
				data = map[string]any{"state": session.Snapshot(), "change": change}
			}
		case "export", "export-session":
			if session == nil {
				return reply(nil, errors.New("Сначала загрузите набор."))
			}
			if action == "export-session" {
				data = session.ResumableExport()
			} else {
				data = session.Export()
			}
		default:
			err = errors.New("Неизвестная команда.")
		}
		return reply(data, err)
	})
	js.Global().Set("reserveCall", handler)
	select {}
}

func loadSession(source string, file, operations js.Value) (*reserve.Session, error) {
	var raw []byte
	switch source {
	case "demo":
		raw = demo
	case "demo-warehouses":
		raw = warehouseDemo
	case "demo-warehouse-classes":
		raw = warehouseClassesDemo
	case "import":
		if !file.InstanceOf(js.Global().Get("Uint8Array")) {
			return nil, errors.New("Файл набора недоступен.")
		}
		size := file.Get("byteLength").Int()
		if size > reserve.MaxDocumentBytes {
			return nil, errors.New("Размер файла превышает 32 МБ.")
		}
		raw = make([]byte, size)
		js.CopyBytesToGo(raw, file)
	default:
		return nil, errors.New("Неизвестный источник данных.")
	}

	session, err := reserve.LoadDocument(raw)
	if err != nil || operations.IsUndefined() {
		return session, err
	}
	// Replay before publishing the session so a failed restoration cannot
	// leave a partly restored dataset in memory.
	for index := 0; index < operations.Length(); index++ {
		operation := operations.Index(index)
		switch operation.Get("action").String() {
		case "recalculate":
			session.RecalculateWithTransfers()
		case "restore-local":
			session.RestoreLocalCalculation()
		case "cancel":
			if _, err := session.Cancel(operation.Get("id").String()); err != nil {
				return nil, err
			}
		case "rebalance":
			if _, err := session.ApplyRebalance(); err != nil {
				return nil, err
			}
		default:
			return nil, errors.New("Неизвестное действие в сохранённом наборе.")
		}
	}
	return session, nil
}

func reply(data any, err error) string {
	response := struct {
		Data     any                     `json:"data"`
		Error    string                  `json:"error,omitempty"`
		Location *reserve.ImportLocation `json:"location,omitempty"`
	}{Data: data}
	if err != nil {
		response.Error = err.Error()
		response.Location = reserve.ImportErrorLocation(err)
	}
	payload, _ := json.Marshal(response)
	return string(payload)
}
