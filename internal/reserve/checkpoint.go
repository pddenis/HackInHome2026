package reserve

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"slices"
)

const (
	MaxInputBytes    = 8 << 20
	MaxDocumentBytes = 32 << 20
	checkpointFormat = "material-reserve-session-v1"
)

var ErrInputTooLarge = errors.New("Размер исходного JSON превышает 8 МБ.")

type Operation struct {
	Action string `json:"action"`
	ID     string `json:"id,omitempty"`
}

type Checkpoint struct {
	Format     string          `json:"format"`
	Input      json.RawMessage `json:"input"`
	Operations []Operation     `json:"operations,omitempty"`
}

type SessionReport struct {
	Export
	Session Checkpoint `json:"session"`
}

func (s *Session) Clone() *Session {
	next := *s
	next.requests = slices.Clone(s.requests)
	next.localStatuses = slices.Clone(s.localStatuses)
	next.operations = slices.Clone(s.operations)
	return &next
}

func (s *Session) Checkpoint() Checkpoint {
	return Checkpoint{
		Format: checkpointFormat, Input: s.inputJSON, Operations: slices.Clone(s.operations),
	}
}

func (s *Session) ResumableExport() SessionReport {
	return SessionReport{Export: s.Export(), Session: s.Checkpoint()}
}

func LoadDocument(raw []byte) (*Session, error) {
	normalized := bytes.TrimPrefix(raw, []byte{0xef, 0xbb, 0xbf})
	var envelope struct {
		Session json.RawMessage `json:"session"`
	}
	if err := json.Unmarshal(normalized, &envelope); err != nil || len(envelope.Session) == 0 {
		return Load(raw)
	}
	if err := rejectDuplicateKeys(normalized); err != nil {
		return nil, locateImportError(normalized, err)
	}
	var checkpoint Checkpoint
	decoder := json.NewDecoder(bytes.NewReader(envelope.Session))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&checkpoint); err != nil {
		return nil, fmt.Errorf("Не удалось прочитать сохранённый сеанс: %w", err)
	}
	return RestoreCheckpoint(checkpoint)
}

func RestoreCheckpoint(checkpoint Checkpoint) (*Session, error) {
	if checkpoint.Format != checkpointFormat {
		return nil, errors.New("Неизвестный формат сохранённого сеанса.")
	}
	session, err := Load(checkpoint.Input)
	if err != nil {
		// Coordinates in the embedded input do not locate the problem in the report.
		return nil, fmt.Errorf("Не удалось восстановить исходный набор: %v", err)
	}
	for _, step := range checkpoint.Operations {
		switch step.Action {
		case "recalculate":
			session.RecalculateWithTransfers()
		case "restore-local":
			session.RestoreLocalCalculation()
		case "cancel":
			if _, err := session.cancel(step.ID, false); err != nil {
				return nil, fmt.Errorf("Не удалось восстановить отмену заявки %q: %v", step.ID, err)
			}
		case "rebalance":
			if _, err := session.ApplyRebalance(); err != nil {
				return nil, err
			}
		default:
			return nil, fmt.Errorf("Неизвестное действие %q в сохранённом наборе.", step.Action)
		}
	}
	return session, nil
}
