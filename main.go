//go:build !js

package main

import (
	"embed"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log"
	"net/http"
	"net/url"
	"os"
	"path"
	"path/filepath"
	"time"

	"example.com/material-reserve/internal/reserve"
)

//go:embed web demo.json examples/demo-warehouses.json examples/demo-warehouse-classes.json
var assets embed.FS

func (app *application) routes() http.Handler {
	web, err := fs.Sub(assets, "web")
	if err != nil {
		panic(err)
	}
	mux := http.NewServeMux()
	mux.Handle("GET /", http.FileServer(http.FS(web)))
	mux.HandleFunc("GET /api/state", app.scoped((*workspace).state))
	mux.HandleFunc("POST /api/import", app.scoped((*workspace).importFile))
	mux.HandleFunc("POST /api/demo", app.scoped((*workspace).loadDemo))
	mux.HandleFunc("POST /api/demo-warehouses", app.scoped((*workspace).loadDemo))
	mux.HandleFunc("POST /api/demo-warehouse-classes", app.scoped((*workspace).loadDemo))
	mux.HandleFunc("POST /api/recalculate", app.scoped((*workspace).changeCalculation))
	mux.HandleFunc("POST /api/restore-local", app.scoped((*workspace).changeCalculation))
	mux.HandleFunc("POST /api/cancel", app.scoped((*workspace).cancel))
	mux.HandleFunc("POST /api/rebalance", app.scoped((*workspace).rebalance))
	mux.HandleFunc("GET /api/export", app.scoped((*workspace).export))
	return mux
}

func main() {
	config, err := os.UserConfigDir()
	if err != nil {
		log.Fatal(err)
	}
	app := &application{storageDir: filepath.Join(config, "HackInHome2026", "workspaces")}
	if err := os.MkdirAll(app.storageDir, 0700); err != nil {
		log.Fatal(err)
	}
	server := &http.Server{
		Addr:              "127.0.0.1:8080",
		Handler:           app.routes(),
		ReadHeaderTimeout: 5 * time.Second,
		ReadTimeout:       15 * time.Second,
		WriteTimeout:      15 * time.Second,
	}
	log.Printf("Откройте http://%s", server.Addr)
	log.Fatal(server.ListenAndServe())
}

func (app *workspace) state(w http.ResponseWriter, _ *http.Request) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.session == nil {
		writeJSON(w, http.StatusOK, nil)
		return
	}
	writeJSON(w, http.StatusOK, app.snapshot())
}

func (app *workspace) importFile(w http.ResponseWriter, r *http.Request) {
	data, err := io.ReadAll(http.MaxBytesReader(w, r.Body, reserve.MaxDocumentBytes))
	if err != nil {
		var overflow *http.MaxBytesError
		if errors.As(err, &overflow) {
			writeError(w, http.StatusRequestEntityTooLarge, "Размер файла превышает 32 МБ.")
			return
		}
		writeError(w, http.StatusBadRequest, "Не удалось прочитать файл.")
		return
	}
	app.replace(w, data, sourceName(r, ""))
}

func (app *workspace) loadDemo(w http.ResponseWriter, r *http.Request) {
	fixture := "demo.json"
	switch r.URL.Path {
	case "/api/demo-warehouses":
		fixture = "examples/demo-warehouses.json"
	case "/api/demo-warehouse-classes":
		fixture = "examples/demo-warehouse-classes.json"
	}
	data, err := assets.ReadFile(fixture)
	if err != nil {
		writeError(w, http.StatusInternalServerError, "Демонстрационный набор недоступен.")
		return
	}
	app.replace(w, data, sourceName(r, path.Base(fixture)))
}

func sourceName(request *http.Request, fallback string) string {
	name, err := url.PathUnescape(request.Header.Get("X-Source-Name"))
	if err != nil || name == "" {
		return fallback
	}
	return name
}

func (app *workspace) replace(w http.ResponseWriter, data []byte, name string) {
	next, err := reserve.LoadDocument(data)
	if err != nil {
		status := http.StatusBadRequest
		if errors.Is(err, reserve.ErrInputTooLarge) {
			status = http.StatusRequestEntityTooLarge
		}
		writeJSON(w, status, struct {
			Error    string                  `json:"error"`
			Location *reserve.ImportLocation `json:"location,omitempty"`
		}{Error: err.Error(), Location: reserve.ImportErrorLocation(err)})
		return
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	if err := app.save(next, name); err != nil {
		writeError(w, http.StatusInternalServerError, "Не удалось сохранить рабочий набор.")
		return
	}
	writeJSON(w, http.StatusOK, app.snapshot())
}

func (app *workspace) changeCalculation(w http.ResponseWriter, r *http.Request) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.session == nil {
		writeError(w, http.StatusConflict, "Сначала загрузите набор.")
		return
	}
	if !app.acceptsRevision(w, r) {
		return
	}
	next := app.session.Clone()
	if r.URL.Path == "/api/restore-local" {
		next.RestoreLocalCalculation()
	} else {
		next.RecalculateWithTransfers()
	}
	if err := app.save(next, app.sourceName); err != nil {
		writeError(w, http.StatusInternalServerError, "Не удалось сохранить расчёт.")
		return
	}
	writeJSON(w, http.StatusOK, app.snapshot())
}

func (app *workspace) cancel(w http.ResponseWriter, r *http.Request) {
	var command struct {
		ID string `json:"id"`
	}
	decoder := json.NewDecoder(http.MaxBytesReader(w, r.Body, reserve.MaxInputBytes))
	if err := decoder.Decode(&command); err != nil || command.ID == "" {
		writeError(w, http.StatusBadRequest, "Укажите номер заявки.")
		return
	}
	if err := decoder.Decode(new(json.RawMessage)); err != io.EOF {
		writeError(w, http.StatusBadRequest, "Ожидается один JSON-объект.")
		return
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.session == nil {
		writeError(w, http.StatusConflict, "Сначала загрузите набор.")
		return
	}
	if !app.acceptsRevision(w, r) {
		return
	}
	next := app.session.Clone()
	result, err := next.Cancel(command.ID)
	switch {
	case errors.Is(err, reserve.ErrUnknownRequest):
		writeError(w, http.StatusNotFound, err.Error())
	case err != nil:
		writeError(w, http.StatusConflict, err.Error())
	default:
		if err := app.save(next, app.sourceName); err != nil {
			writeError(w, http.StatusInternalServerError, "Не удалось сохранить отмену резерва.")
			return
		}
		writeJSON(w, http.StatusOK, struct {
			State  workspaceState       `json:"state"`
			Change reserve.Cancellation `json:"change"`
		}{app.snapshot(), result})
	}
}

func (app *workspace) export(w http.ResponseWriter, r *http.Request) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.session == nil {
		writeError(w, http.StatusConflict, "Сначала загрузите набор.")
		return
	}
	if !app.acceptsRevision(w, r) {
		return
	}
	w.Header().Set("Content-Disposition", `attachment; filename="reserve-result.json"`)
	if r.URL.Query().Get("session") == "1" {
		writeJSON(w, http.StatusOK, app.session.ResumableExport())
		return
	}
	writeJSON(w, http.StatusOK, app.session.Export())
}

func (app *workspace) rebalance(w http.ResponseWriter, r *http.Request) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.session == nil {
		writeError(w, http.StatusConflict, "Сначала загрузите набор.")
		return
	}
	if !app.acceptsRevision(w, r) {
		return
	}
	next := app.session.Clone()
	change, err := next.ApplyRebalance()
	if err != nil {
		writeError(w, http.StatusConflict, err.Error())
		return
	}
	if err := app.save(next, app.sourceName); err != nil {
		writeError(w, http.StatusInternalServerError, "Не удалось сохранить перераспределение.")
		return
	}
	writeJSON(w, http.StatusOK, struct {
		State  workspaceState           `json:"state"`
		Change *reserve.RebalanceChange `json:"change"`
	}{app.snapshot(), change})
}

func writeError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func writeJSON(w http.ResponseWriter, status int, payload any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	encoder := json.NewEncoder(w)
	encoder.SetIndent("", "  ")
	if err := encoder.Encode(payload); err != nil {
		log.Printf("Ошибка отправки JSON: %v", err)
	}
}
