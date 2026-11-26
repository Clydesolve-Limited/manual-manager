package main

import (
	"compress/gzip"
	"errors"
	"io"
	"log"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	"github.com/go-chi/chi/v5"
)

// sanitizeHeaderValue removes dangerous characters from HTTP header values
// to prevent header injection attacks.
func sanitizeHeaderValue(s string) string {
	s = strings.ReplaceAll(s, "\r", "")
	s = strings.ReplaceAll(s, "\n", "")
	s = strings.ReplaceAll(s, "\x00", "")
	s = strings.ReplaceAll(s, "\"", "'")
	return s
}

func (s *server) HomeHandler(w http.ResponseWriter, r *http.Request) {
	manuals, err := GetAllManuals(s.db)
	if err != nil {
		http.Error(w, "Failed to load manuals", http.StatusInternalServerError)
		return
	}

	// The response may already be partially written when rendering fails,
	// so there is no status left to change: log it server-side instead.
	if err := s.templates.ExecuteTemplate(w, "index.html", IndexData{Manuals: manuals}); err != nil {
		log.Printf("error rendering template index.html: %v", err)
	}
}

func (s *server) NewManualFormHandler(w http.ResponseWriter, r *http.Request) {
	// Response may be partially written on failure; log server-side.
	if err := s.templates.ExecuteTemplate(w, "form.html", FormData{Manual: &Manual{}}); err != nil {
		log.Printf("error rendering template form.html: %v", err)
	}
}

func (s *server) CreateManualHandler(w http.ResponseWriter, r *http.Request) {
	// Cap the request body so an oversized upload is rejected with 413
	// instead of being read into memory/disk.
	r.Body = http.MaxBytesReader(w, r.Body, maxRequestBodyBytes)
	// Clean up multipart temp files on every exit path, including errors
	// below (placed before ParseMultipartForm so r.MultipartForm may exist
	// even when parsing fails part-way).
	defer func() {
		if r.MultipartForm != nil {
			_ = r.MultipartForm.RemoveAll()
		}
	}()

	err := r.ParseMultipartForm(1 << 20) // 1MB in RAM; larger file parts spill to temp files
	if err != nil {
		var mbe *http.MaxBytesError
		if errors.As(err, &mbe) {
			http.Error(w, "Request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "Failed to parse form", http.StatusBadRequest)
		return
	}

	name := r.Form.Get("name")
	if name == "" {
		if err := s.templates.ExecuteTemplate(w, "form.html", FormData{
			Manual: &Manual{Name: name},
			Error:  "Name is required",
		}); err != nil {
			log.Printf("error rendering template form.html: %v", err)
		}
		return
	}
	if len(name) > maxNameLen {
		if err := s.templates.ExecuteTemplate(w, "form.html", FormData{
			Manual: &Manual{Name: name},
			Error:  "Name is too long",
		}); err != nil {
			log.Printf("error rendering template form.html: %v", err)
		}
		return
	}

	fileHeader := r.MultipartForm.File["manual_file"]
	if len(fileHeader) == 0 {
		if err := s.templates.ExecuteTemplate(w, "form.html", FormData{
			Manual: &Manual{Name: name},
			Error:  "Please select a file",
		}); err != nil {
			log.Printf("error rendering template form.html: %v", err)
		}
		return
	}

	// Validate file type (case-insensitive: ".PDF" is accepted)
	ext := strings.ToLower(filepath.Ext(fileHeader[0].Filename))
	if ext != ".pdf" && ext != ".html" && ext != ".htm" {
		if err := s.templates.ExecuteTemplate(w, "form.html", FormData{
			Manual: &Manual{Name: name},
			Error:  "Only PDF and HTML files are accepted",
		}); err != nil {
			log.Printf("error rendering template form.html: %v", err)
		}
		return
	}

	// Determine content type
	contentType := "application/pdf"
	if ext == ".html" || ext == ".htm" {
		contentType = "text/html"
	}

	// Create manual record first to get ID
	manual := &Manual{
		Name:        name,
		ContentType: contentType,
		Size:        fileHeader[0].Size,
	}

	id, err := CreateManual(s.db, manual)
	if err != nil {
		http.Error(w, "Failed to create manual", http.StatusInternalServerError)
		return
	}

	// Save file with ID-based naming
	if _, err := saveManualFile(s.db, id, fileHeader[0]); err != nil {
		log.Printf("error saving manual file: %v", err)
		// Roll back the record so a failed save never leaves an orphan.
		if derr := DeleteManual(s.db, id); derr != nil {
			log.Printf("failed to roll back manual %d: %v", id, derr)
		}
		http.Error(w, "Failed to save file", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *server) EditManualFormHandler(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}

	manual, err := GetManual(s.db, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	w.Header().Set("Cache-Control", "no-cache, no-store, must-revalidate")
	if err := s.templates.ExecuteTemplate(w, "form.html", FormData{Manual: manual, IsEdit: true}); err != nil {
		log.Printf("error rendering template form.html: %v", err)
	}
}

func (s *server) UpdateManualHandler(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}

	existing, err := GetManual(s.db, id)
	if err != nil {
		http.NotFound(w, r)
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
			http.Error(w, "Request body too large", http.StatusRequestEntityTooLarge)
			return
		}
		http.Error(w, "Failed to parse form", http.StatusBadRequest)
		return
	}

	name := r.Form.Get("name")
	if name == "" {
		if err := s.templates.ExecuteTemplate(w, "form.html", FormData{
			Manual: &Manual{ID: id, Name: name, ContentType: existing.ContentType, Size: existing.Size},
			Error:  "Name is required",
			IsEdit: true,
		}); err != nil {
			log.Printf("error rendering template form.html: %v", err)
		}
		return
	}
	if len(name) > maxNameLen {
		if err := s.templates.ExecuteTemplate(w, "form.html", FormData{
			Manual: &Manual{ID: id, Name: name, ContentType: existing.ContentType, Size: existing.Size},
			Error:  "Name is too long",
			IsEdit: true,
		}); err != nil {
			log.Printf("error rendering template form.html: %v", err)
		}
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
			if err := s.templates.ExecuteTemplate(w, "form.html", FormData{
				Manual: manual,
				Error:  "Only PDF and HTML files are accepted",
				IsEdit: true,
			}); err != nil {
				log.Printf("error rendering template form.html: %v", err)
			}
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
		http.Error(w, "Failed to update manual", http.StatusInternalServerError)
		return
	}

	// Save new file if uploaded. The old file is only removed after the new
	// one has been written successfully, closing the window where a failed
	// save destroyed the previous file.
	if len(fileHeader) > 0 {
		newFilename, err := saveManualFile(s.db, id, fileHeader[0])
		if err != nil {
			log.Printf("error saving manual file: %v", err)
			http.Error(w, "Failed to save file", http.StatusInternalServerError)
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

	http.Redirect(w, r, "/", http.StatusSeeOther)
}

func (s *server) DeleteManualHandler(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}

	manual, err := GetManual(s.db, id)
	if err != nil {
		http.NotFound(w, r)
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
		http.Error(w, "Failed to delete manual", http.StatusInternalServerError)
		return
	}

	http.Redirect(w, r, "/", http.StatusSeeOther)
}

// ServeManualHandler serves the manual file for preview (inline)
func (s *server) ServeManualHandler(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}

	manual, err := GetManual(s.db, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	filePath, ok := uploadFilePath(manual.Filename)
	if !ok {
		// Poisoned filename would escape uploads/; refuse before opening.
		http.NotFound(w, r)
		return
	}
	// Content-type allowlist: only the two types this app produces may be
	// served inline (defense against poisoned DB content types).
	if manual.ContentType != "application/pdf" && manual.ContentType != "text/html" {
		http.NotFound(w, r)
		return
	}

	file, err := os.Open(filePath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// Read-only handle: a close error after streaming is not actionable.
	defer func() { _ = file.Close() }()

	gz, err := gzip.NewReader(file)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// Close returns only the pending read error, already logged by io.Copy.
	defer func() { _ = gz.Close() }()

	w.Header().Set("Content-Type", manual.ContentType)
	w.Header().Set("Content-Disposition", "inline")
	if manual.ContentType == "text/html" {
		// Replaces the global CSP for this response only. A token-less
		// `sandbox` blocks ALL script execution in the document (no
		// allow-scripts), so uploaded HTML renders as a script-free preview
		// and stored XSS cannot run at all. PDF preview is unaffected.
		w.Header().Set("Content-Security-Policy", "sandbox; frame-ancestors 'self'; object-src 'none'")
	}
	if _, err := io.Copy(w, gz); err != nil {
		log.Printf("error streaming manual %d: %v", manual.ID, err)
	}
}

// DownloadManualHandler serves the manual file as a download (attachment)
func (s *server) DownloadManualHandler(w http.ResponseWriter, r *http.Request) {
	id, err := strconv.Atoi(chi.URLParam(r, "id"))
	if err != nil {
		http.NotFound(w, r)
		return
	}

	manual, err := GetManual(s.db, id)
	if err != nil {
		http.NotFound(w, r)
		return
	}

	// Same traversal guard as the view path; content types are intentionally
	// NOT allowlisted here — downloads stay attachment-only for any type.
	filePath, ok := uploadFilePath(manual.Filename)
	if !ok {
		http.NotFound(w, r)
		return
	}
	file, err := os.Open(filePath)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// Read-only handle: a close error after streaming is not actionable.
	defer func() { _ = file.Close() }()

	gz, err := gzip.NewReader(file)
	if err != nil {
		http.NotFound(w, r)
		return
	}
	// Close returns only the pending read error, already logged by io.Copy.
	defer func() { _ = gz.Close() }()

	// Determine download filename based on content type
	downloadName := manual.Name
	switch manual.ContentType {
	case "application/pdf":
		downloadName += ".pdf"
	case "text/html":
		downloadName += ".html"
	}

	w.Header().Set("Content-Type", manual.ContentType)
	w.Header().Set("Content-Disposition", "attachment; filename=\""+sanitizeHeaderValue(downloadName)+"\"")
	if _, err := io.Copy(w, gz); err != nil {
		log.Printf("error streaming manual %d: %v", manual.ID, err)
	}
}
