//go:build !js

package main

import (
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"sync"

	"example.com/material-reserve/internal/reserve"
)

type application struct {
	mu         sync.Mutex
	workspaces map[string]*workspace
	storageDir string
}

type workspace struct {
	mu         sync.Mutex
	session    *reserve.Session
	sourceName string
	revision   string
	filename   string
}

type storedWorkspace struct {
	Checkpoint reserve.Checkpoint `json:"checkpoint"`
	SourceName string             `json:"source_name"`
	Revision   string             `json:"revision"`
}

type workspaceState struct {
	reserve.Snapshot
	SourceName string `json:"source_name,omitempty"`
	Revision   string `json:"revision"`
}

var workspaceIDPattern = regexp.MustCompile(`^[a-z0-9-]{1,64}$`)

func (app *application) scoped(handler func(*workspace, http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		id := r.Header.Get("X-Workspace-ID")
		if id == "" && r.URL.Path == "/api/export" {
			id = r.URL.Query().Get("workspace")
		}
		if id == "" {
			id = "_default"
		} else if !workspaceIDPattern.MatchString(id) {
			writeError(w, http.StatusBadRequest, "Некорректный идентификатор рабочего набора.")
			return
		}
		current, err := app.getWorkspace(id)
		if err != nil {
			writeError(w, http.StatusInternalServerError, "Не удалось открыть сохранённый рабочий набор.")
			return
		}
		handler(current, w, r)
	}
}

func (app *application) getWorkspace(id string) (*workspace, error) {
	app.mu.Lock()
	defer app.mu.Unlock()
	if current := app.workspaces[id]; current != nil {
		return current, nil
	}
	current := &workspace{}
	if app.storageDir != "" {
		current.filename = filepath.Join(app.storageDir, id+".json")
		if err := current.load(); err != nil {
			return nil, err
		}
	}
	if app.workspaces == nil {
		app.workspaces = make(map[string]*workspace)
	}
	app.workspaces[id] = current
	return current, nil
}

func (current *workspace) load() error {
	data, err := os.ReadFile(current.filename)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	var saved storedWorkspace
	if err := json.Unmarshal(data, &saved); err != nil {
		return err
	}
	session, err := reserve.RestoreCheckpoint(saved.Checkpoint)
	if err != nil {
		return err
	}
	current.session, current.sourceName, current.revision = session, saved.SourceName, saved.Revision
	return nil
}

func (current *workspace) snapshot() workspaceState {
	return workspaceState{current.session.Snapshot(), current.sourceName, current.revision}
}

func (current *workspace) acceptsRevision(w http.ResponseWriter, r *http.Request) bool {
	revision := r.Header.Get("X-Dataset-Revision")
	if revision == "" && r.URL.Path == "/api/export" {
		revision = r.URL.Query().Get("revision")
	}
	if revision != "" && revision != current.revision {
		writeError(w, http.StatusConflict, "Рабочий набор изменился. Обновите страницу и повторите действие.")
		return false
	}
	return true
}

func (current *workspace) save(next *reserve.Session, name string) error {
	var token [16]byte
	if _, err := rand.Read(token[:]); err != nil {
		return err
	}
	revision := hex.EncodeToString(token[:])
	if current.filename != "" {
		saved := storedWorkspace{next.Checkpoint(), name, revision}
		if err := storeWorkspace(current.filename, saved); err != nil {
			return err
		}
	}
	current.session, current.sourceName, current.revision = next, name, revision
	return nil
}

func storeWorkspace(destination string, saved storedWorkspace) error {
	temp, err := os.CreateTemp(filepath.Dir(destination), ".workspace-*.tmp")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	writeErr := json.NewEncoder(temp).Encode(saved)
	closeErr := temp.Close()
	if err := errors.Join(writeErr, closeErr); err != nil {
		return fmt.Errorf("save workspace: %w", err)
	}
	return os.Rename(temp.Name(), destination)
}
