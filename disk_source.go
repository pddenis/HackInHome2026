//go:build !js

package main

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"log"
	"net"
	"net/http"
	"os"
	"path/filepath"

	"example.com/material-reserve/internal/reserve"
)

type diskSource struct {
	path   string
	digest [sha256.Size]byte
}

var errDiskSourceChanged = errors.New("Исходный файл был изменён на диске. Откройте его заново перед записью.")

func readDiskFile(path string) ([]byte, os.FileMode, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, 0, err
	}
	if !info.Mode().IsRegular() {
		return nil, 0, errors.New("выберите обычный файл JSON")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, 0, err
	}
	defer file.Close()
	raw, err := io.ReadAll(io.LimitReader(file, maxImportBytes+1))
	if err != nil {
		return nil, 0, err
	}
	if len(raw) > maxImportBytes {
		return nil, 0, errors.New("размер файла превышает 8 МБ")
	}
	return raw, info.Mode().Perm(), nil
}

func (app *application) openDiskSource(input string) error {
	path, err := filepath.Abs(input)
	if err != nil {
		return err
	}
	path, err = filepath.EvalSymlinks(path)
	if err != nil {
		return err
	}
	raw, _, err := readDiskFile(path)
	if err != nil {
		return err
	}
	session, err := reserve.Load(raw)
	if err != nil {
		return err
	}
	app.session = session
	app.sourceName = filepath.Base(input)
	app.sourceDisk = &diskSource{path: path, digest: sha256.Sum256(raw)}
	return nil
}

func (source *diskSource) mustMatchDisk() (os.FileMode, error) {
	raw, mode, err := readDiskFile(source.path)
	if err != nil {
		return 0, err
	}
	if sha256.Sum256(raw) != source.digest {
		return 0, errDiskSourceChanged
	}
	return mode, nil
}

func (source *diskSource) save(document json.RawMessage) error {
	mode, err := source.mustMatchDisk()
	if err != nil {
		return err
	}
	var formatted bytes.Buffer
	if err := json.Indent(&formatted, document, "", "  "); err != nil {
		return err
	}
	formatted.WriteByte('\n')
	if formatted.Len() > maxImportBytes {
		formatted.Reset()
		formatted.Write(document)
	}
	temp, err := os.CreateTemp(filepath.Dir(source.path), ".reserve-*.json")
	if err != nil {
		return err
	}
	defer os.Remove(temp.Name())
	defer temp.Close()
	if err := temp.Chmod(mode); err != nil {
		return err
	}
	if _, err := temp.Write(formatted.Bytes()); err != nil {
		return err
	}
	if err := temp.Sync(); err != nil {
		return err
	}
	if err := temp.Close(); err != nil {
		return err
	}
	if _, err := source.mustMatchDisk(); err != nil {
		return err
	}
	if err := os.Rename(temp.Name(), source.path); err != nil {
		return err
	}
	source.digest = sha256.Sum256(formatted.Bytes())
	return nil
}

func (app *application) saveSource(w http.ResponseWriter, r *http.Request) {
	host, _, err := net.SplitHostPort(r.Host)
	if err != nil {
		host = r.Host
	}
	if host != "127.0.0.1" && host != "localhost" {
		writeError(w, http.StatusForbidden, "Для записи в файл откройте приложение по локальному адресу.")
		return
	}
	app.mu.Lock()
	defer app.mu.Unlock()
	if app.sourceDisk == nil {
		writeError(w, http.StatusConflict, "Набор открыт без привязки к исходному файлу.")
		return
	}
	source := app.session.Source()
	if r.Header.Get("If-Match") != source.Revision {
		writeError(w, http.StatusConflict, reserve.ErrSourceChanged.Error())
		return
	}
	if err := app.sourceDisk.save(source.Document); err != nil {
		if errors.Is(err, errDiskSourceChanged) {
			writeError(w, http.StatusConflict, err.Error())
			return
		}
		log.Printf("Сохранение исходного файла: %v", err)
		writeError(w, http.StatusInternalServerError, "Не удалось записать исходный JSON. Проверьте доступ к файлу и папке.")
		return
	}
	writeJSON(w, http.StatusOK, map[string]string{"name": app.sourceName})
}
