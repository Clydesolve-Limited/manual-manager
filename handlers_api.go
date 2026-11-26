package main

import (
	"encoding/json"
	"errors"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
)

// writeJSON writes a JSON response with the given status code.
func writeJSON(w http.ResponseWriter, status int, v interface{}) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Printf("json encode error: %v", err)
	}
}

// writeJSONError writes a JSON error response with the given status code.
func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}

func (s *server) APIListManuals(w http.ResponseWriter, r *http.Request) {
	manuals, err := GetAllManuals(s.db)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to fetch manuals")
		return
	}

	// An empty table yields a nil slice; serialise it as [] not null.
	// (GetAllManuals' nil contract is pinned by a storage-level test and
	// must not change.)
	if manuals == nil {
		manuals = []Manual{}
	}

	writeJSON(w, http.StatusOK, manuals)
}

func (s *server) APIGetManual(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "Manual not found")
		return
	}

	manual, err := GetManual(s.db, id)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "Manual not found")
		return
	}

	writeJSON(w, http.StatusOK, manual)
}

func (s *server) APICreateManual(w http.ResponseWriter, r *http.Request) {
	// Cap the request body so an oversized upload is rejected with 413.
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	// Clean up multipart temp files on every exit path, including errors.
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	err := r.ParseMultipartForm(1 << 20) // 1MB in RAM; larger file parts spill to temp files
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "Request body too large")
			return
		}
		writeJSONError(w, http.StatusBadRequest, "Failed to parse form")
		return
	}

	name := r.Form.Get("name")
	if name == "" {
		writeJSONError(w, http.StatusBadRequest, "Name is required")
		return
	}
	if len(name) > maxNameLen {
		writeJSONError(w, http.StatusBadRequest, "Name is too long")
		return
	}

	fileHeader := r.MultipartForm.File["manual_file"]
	if len(fileHeader) == 0 {
		writeJSONError(w, http.StatusBadRequest, "Please select a file")
		return
	}

	// Validate file type (case-insensitive: ".PDF" is accepted)
	ext := strings.ToLower(filepath.Ext(fileHeader[0].Filename))
	if ext != ".pdf" && ext != ".html" && ext != ".htm" {
		writeJSONError(w, http.StatusBadRequest, "Only PDF and HTML files are accepted")
		return
	}

	// Determine content type
	contentType := "application/pdf"
	if ext == ".html" || ext == ".htm" {
		contentType = "text/html"
	}

	// Create manual record
	manual := &Manual{
		Name:        name,
		ContentType: contentType,
		Size:        fileHeader[0].Size,
	}

	id, err := CreateManual(s.db, manual)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to create manual")
		return
	}

	// Save file with ID-based naming
	if _, err := saveManualFile(s.db, id, fileHeader[0]); err != nil {
		log.Printf("error saving manual file: %v", err)
		// Roll back the record so a failed save never leaves an orphan.
		if derr := DeleteManual(s.db, id); derr != nil {
			log.Printf("failed to roll back manual %d: %v", id, derr)
		}
		writeJSONError(w, http.StatusInternalServerError, "Failed to save file")
		return
	}

	// Fetch the created manual to return full data
	created, err := GetManual(s.db, id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to fetch created manual")
		return
	}

	writeJSON(w, http.StatusCreated, created)
}

func (s *server) APIUpdateManual(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "Manual not found")
		return
	}

	existing, err := GetManual(s.db, id)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "Manual not found")
		return
	}

	// Cap the request body so an oversized upload is rejected with 413.
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	// Clean up multipart temp files on every exit path, including errors.
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	err = r.ParseMultipartForm(1 << 20) // 1MB in RAM; larger file parts spill to temp files
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			writeJSONError(w, http.StatusRequestEntityTooLarge, "Request body too large")
			return
		}
		writeJSONError(w, http.StatusBadRequest, "Failed to parse form")
		return
	}

	name := r.Form.Get("name")
	if name == "" {
		writeJSONError(w, http.StatusBadRequest, "Name is required")
		return
	}
	if len(name) > maxNameLen {
		writeJSONError(w, http.StatusBadRequest, "Name is too long")
		return
	}

	manual := &Manual{
		ID:          id,
		Name:        name,
		Filename:    existing.Filename,
		ContentType: existing.ContentType,
		Size:        existing.Size,
	}

	// Check if a new file was uploaded
	fileHeader := r.MultipartForm.File["manual_file"]
	if len(fileHeader) > 0 {
		// Validate file type (case-insensitive: ".PDF" is accepted)
		ext := strings.ToLower(filepath.Ext(fileHeader[0].Filename))
		if ext != ".pdf" && ext != ".html" && ext != ".htm" {
			writeJSONError(w, http.StatusBadRequest, "Only PDF and HTML files are accepted")
			return
		}

		// Determine content type
		contentType := "application/pdf"
		if ext == ".html" || ext == ".htm" {
			contentType = "text/html"
		}
		manual.ContentType = contentType
		manual.Size = fileHeader[0].Size
	}

	// Write the metadata first; this keeps the OLD filename, so the record
	// still points at a file that exists on disk.
	err = UpdateManual(s.db, manual)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to update manual")
		return
	}

	// Save new file if uploaded. The old file is only removed after the new
	// one has been written successfully, closing the window where a failed
	// save destroyed the previous file.
	if len(fileHeader) > 0 {
		newFilename, err := saveManualFile(s.db, id, fileHeader[0])
		if err != nil {
			log.Printf("error saving manual file: %v", err)
			writeJSONError(w, http.StatusInternalServerError, "Failed to save file")
			return
		}

		// Remove the old file only when it differs from the new one (a
		// same-second re-upload of the same name must not delete the new file),
		// and only if its stored name is safe — a poisoned DB row must never
		// reach os.Remove.
		if existing.Filename != "" && existing.Filename != newFilename {
			if p, ok := uploadFilePath(existing.Filename); ok {
				if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
					log.Printf("warning: failed to delete file %s: %v", existing.Filename, err)
				}
			} else {
				log.Printf("warning: manual %d has unsafe filename %q; skipping old-file removal", id, existing.Filename)
			}
		}
	}

	// Fetch updated manual
	updated, err := GetManual(s.db, id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to fetch updated manual")
		return
	}

	writeJSON(w, http.StatusOK, updated)
}

func (s *server) APIDeleteManual(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "Manual not found")
		return
	}

	manual, err := GetManual(s.db, id)
	if err != nil {
		writeJSONError(w, http.StatusNotFound, "Manual not found")
		return
	}

	// Remove file from disk; a filename that would escape uploads/ (poisoned
	// DB row) is never touched, but the record is deleted either way.
	if manual.Filename != "" {
		if p, ok := uploadFilePath(manual.Filename); ok {
			if err := os.Remove(p); err != nil && !os.IsNotExist(err) {
				log.Printf("warning: failed to delete file %s: %v", manual.Filename, err)
			}
		} else {
			log.Printf("warning: manual %d has unsafe filename %q; skipping file removal", id, manual.Filename)
		}
	}

	err = DeleteManual(s.db, id)
	if err != nil {
		writeJSONError(w, http.StatusInternalServerError, "Failed to delete manual")
		return
	}

	w.WriteHeader(http.StatusNoContent)
}
