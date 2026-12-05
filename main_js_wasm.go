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

const maxImportBytes = 8 << 20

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
		case "source":
			if session == nil {
				return reply(nil, errors.New("Сначала загрузите набор."))
			}
			data = session.Source()
		case "edit":
			if session == nil {
				return reply(nil, errors.New("Сначала загрузите набор."))
			}
			input := args[1]
			raw, readErr := readFile(input.Get("file"))
			if readErr != nil {
				return reply(nil, readErr)
			}
			next, editErr := session.Edit(raw, input.Get("revision").String())
			if editErr != nil {
				return reply(nil, editErr)
			}
			session = next
			data = map[string]any{"state": session.Snapshot(), "excluded": session.CancelledIDs()}
		case "demo", "demo-warehouses", "import", "restore":
			source, file := action, args[1]
			var cancelled, excluded []string
			if action == "restore" {
				record := args[1]
				source, file = record.Get("source").String(), record.Get("file")
				cancelled = readIDs(record.Get("cancelled"))
				excluded = readIDs(record.Get("excluded"))
			}
			var next *reserve.Session
			next, err = loadSession(source, file, cancelled, excluded)
			if err == nil {
				session = next
				data = session.Snapshot()
			}
		case "cancel":
			if session == nil {
				return reply(nil, errors.New("Сначала загрузите набор."))
			}
			var change reserve.Cancellation
			change, err = session.Cancel(args[1].String())
			if err == nil {
				data = map[string]any{"state": session.Snapshot(), "change": change}
			}
		case "export":
			if session == nil {
				return reply(nil, errors.New("Сначала загрузите набор."))
			}
			data = session.Export()
		default:
			err = errors.New("Неизвестная команда.")
		}
		return reply(data, err)
	})
	js.Global().Set("reserveCall", handler)
	select {}
}

func readIDs(ids js.Value) []string {
	if !ids.Truthy() {
		return nil
	}
	result := make([]string, ids.Length())
	for index := range result {
		result[index] = ids.Index(index).String()
	}
	return result
}

func readFile(file js.Value) ([]byte, error) {
	if !file.InstanceOf(js.Global().Get("Uint8Array")) {
		return nil, errors.New("Файл набора недоступен.")
	}
	size := file.Get("byteLength").Int()
	if size > maxImportBytes {
		return nil, errors.New("Размер файла превышает 8 МБ.")
	}
	data := make([]byte, size)
	js.CopyBytesToGo(data, file)
	return data, nil
}

func loadSession(source string, file js.Value, cancelled, excluded []string) (*reserve.Session, error) {
	var raw []byte
	switch source {
	case "demo":
		raw = demo
	case "demo-warehouses":
		raw = warehouseDemo
	case "import":
		var err error
		if raw, err = readFile(file); err != nil {
			return nil, err
		}
	default:
		return nil, errors.New("Неизвестный источник данных.")
	}

	session, err := reserve.RestoreSource(raw, excluded)
	if err != nil {
		return nil, err
	}
	// Replay before publishing the session so a failed restoration cannot
	// leave a partly restored dataset in memory.
	for _, id := range cancelled {
		if _, err := session.Cancel(id); err != nil {
			return nil, err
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
