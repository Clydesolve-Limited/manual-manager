package main

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

// createViaWeb performs a successful multipart POST to /manuals through the
// router and returns the stored manual record.
func createViaWeb(t *testing.T, s *server, router http.Handler, name, fname string, data []byte) Manual {
	t.Helper()
	req := multipartRequest(t, http.MethodPost, "/manuals",
		map[string]string{"name": name},
		uploadFile{field: "manual_file", name: fname, data: data},
	)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther {
		t.Fatalf("create %q: status = %d, body = %s", name, rec.Code, rec.Body.String())
	}
	var id int
	if err := s.db.QueryRow("SELECT id FROM manuals ORDER BY id DESC LIMIT 1").Scan(&id); err != nil {
		t.Fatalf("lookup created id: %v", err)
	}
	m, err := GetManual(s.db, id)
	if err != nil {
		t.Fatalf("get created manual: %v", err)
	}
	return *m
}

func TestHomeHandler(t *testing.T) {
	t.Run("empty list", func(t *testing.T) {
		_, router := newTestServer(t)
		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, "No manuals yet") {
			t.Error("empty state message missing from body")
		}
	})

	t.Run("renders manuals", func(t *testing.T) {
		s, router := newTestServer(t)
		seedManual(t, s.db, Manual{Name: "Fridge Manual", ContentType: "application/pdf", Size: 10})
		seedManual(t, s.db, Manual{Name: "Oven Manual", ContentType: "text/html", Size: 20})

		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		for _, want := range []string{"Fridge Manual", "Oven Manual", "/manuals/", "/edit", "/view", "/raw", "/delete"} {
			if !strings.Contains(body, want) {
				t.Errorf("body missing %q", want)
			}
		}
		if !strings.Contains(body, "badge-pdf") || !strings.Contains(body, "badge-html") {
			t.Error("content-type badges missing from body")
		}
	})

	t.Run("db error returns 500", func(t *testing.T) {
		s, router := newTestServer(t)
		s.db.Close()

		req := httptest.NewRequest(http.MethodGet, "/", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
	})
}

func TestNewManualFormHandler(t *testing.T) {
	_, router := newTestServer(t)
	req := httptest.NewRequest(http.MethodGet, "/manuals/new", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	body := rec.Body.String()
	for _, want := range []string{`action="/manuals"`, `enctype="multipart/form-data"`, `name="name"`, `name="manual_file"`} {
		if !strings.Contains(body, want) {
			t.Errorf("form missing %q", want)
		}
	}
}

func TestCreateManualHandler(t *testing.T) {
	t.Run("success pdf", func(t *testing.T) {
		s, router := newTestServer(t)
		data := []byte("%PDF-1.4 fake pdf content")

		req := multipartRequest(t, http.MethodPost, "/manuals",
			map[string]string{"name": "Washer"},
			uploadFile{field: "manual_file", name: "washer manual.pdf", data: data},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303; body = %s", rec.Code, rec.Body.String())
		}
		if loc := rec.Header().Get("Location"); loc != "/" {
			t.Errorf("Location = %q, want /", loc)
		}

		list, err := GetAllManuals(s.db)
		if err != nil {
			t.Fatalf("GetAllManuals: %v", err)
		}
		if len(list) != 1 {
			t.Fatalf("manuals = %d, want 1", len(list))
		}
		m := list[0]
		if m.Name != "Washer" {
			t.Errorf("Name = %q, want Washer", m.Name)
		}
		if m.ContentType != "application/pdf" {
			t.Errorf("ContentType = %q, want application/pdf", m.ContentType)
		}
		if m.Size != int64(len(data)) {
			t.Errorf("Size = %d, want %d", m.Size, len(data))
		}
		wantPattern := regexp.MustCompile(`^` + itoa(m.ID) + `_[0-9]{14}_washer-manual\.pdf\.gz$`)
		if !wantPattern.MatchString(m.Filename) {
			t.Errorf("Filename = %q, want pattern %s", m.Filename, wantPattern)
		}
		if got := readStoredFile(t, m.Filename); string(got) != string(data) {
			t.Errorf("stored content = %q, want %q", got, data)
		}
	})

	t.Run("success html", func(t *testing.T) {
		s, router := newTestServer(t)
		m := createViaWeb(t, s, router, "Web Page", "page.htm", []byte("<html>hi</html>"))
		if m.ContentType != "text/html" {
			t.Errorf("ContentType = %q, want text/html", m.ContentType)
		}
	})

	t.Run("missing name", func(t *testing.T) {
		s, router := newTestServer(t)
		req := multipartRequest(t, http.MethodPost, "/manuals",
			map[string]string{"name": ""},
			uploadFile{field: "manual_file", name: "x.pdf", data: []byte("x")},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (form re-render)", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Name is required") {
			t.Error("validation message missing")
		}
		assertNoManuals(t, s)
	})

	t.Run("missing file", func(t *testing.T) {
		s, router := newTestServer(t)
		req := multipartRequest(t, http.MethodPost, "/manuals",
			map[string]string{"name": "No File"},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (form re-render)", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Please select a file") {
			t.Error("validation message missing")
		}
		assertNoManuals(t, s)
	})

	t.Run("rejected extension", func(t *testing.T) {
		s, router := newTestServer(t)
		req := multipartRequest(t, http.MethodPost, "/manuals",
			map[string]string{"name": "Exe"},
			uploadFile{field: "manual_file", name: "virus.exe", data: []byte("MZ")},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (form re-render)", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Only PDF and HTML files are accepted") {
			t.Error("extension validation message missing")
		}
		assertNoManuals(t, s)
		if files := listUploads(t); len(files) != 0 {
			t.Errorf("uploads not empty: %v", files)
		}
	})

	// Fixed 2026-11-25: uppercase extensions are now accepted — the extension
	// check is case-insensitive, so "Manual.PDF" is stored as application/pdf.
	t.Run("uppercase extension accepted", func(t *testing.T) {
		s, router := newTestServer(t)
		req := multipartRequest(t, http.MethodPost, "/manuals",
			map[string]string{"name": "Upper"},
			uploadFile{field: "manual_file", name: "Manual.PDF", data: []byte("%PDF")},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303; body = %s", rec.Code, rec.Body.String())
		}
		list, err := GetAllManuals(s.db)
		if err != nil {
			t.Fatalf("GetAllManuals: %v", err)
		}
		if len(list) != 1 {
			t.Fatalf("manuals = %d, want 1", len(list))
		}
		if list[0].ContentType != "application/pdf" {
			t.Errorf("ContentType = %q, want application/pdf", list[0].ContentType)
		}
	})

	t.Run("non-multipart body", func(t *testing.T) {
		s, router := newTestServer(t)
		req := httptest.NewRequest(http.MethodPost, "/manuals", strings.NewReader("name=x"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Failed to parse form") {
			t.Error("error message missing")
		}
		assertNoManuals(t, s)
	})

	// Fixed 2026-11-25: a storage failure now rolls the record back, so the
	// 500 response leaves neither an orphan record nor a file behind.
	t.Run("storage failure returns 500 and leaves no orphan record", func(t *testing.T) {
		if os.Geteuid() == 0 {
			t.Skip("running as root; directory permissions are not enforced")
		}
		s, router := newTestServer(t)

		if err := os.Chmod(uploadsDir, 0o555); err != nil {
			t.Fatalf("chmod uploads: %v", err)
		}
		t.Cleanup(func() { _ = os.Chmod(uploadsDir, 0o755) })

		req := multipartRequest(t, http.MethodPost, "/manuals",
			map[string]string{"name": "Doomed"},
			uploadFile{field: "manual_file", name: "doomed.pdf", data: []byte("%PDF")},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Failed to save file") {
			t.Error("error message missing")
		}
		assertNoManuals(t, s)
		if files := listUploads(t); len(files) != 0 {
			t.Errorf("uploads not empty: %v", files)
		}
	})
}

func TestEditManualFormHandler(t *testing.T) {
	t.Run("renders existing manual", func(t *testing.T) {
		s, router := newTestServer(t)
		m := seedManual(t, s.db, Manual{Name: "Coffee Maker", ContentType: "application/pdf", Size: 5})

		req := httptest.NewRequest(http.MethodGet, "/manuals/"+itoa(m.ID)+"/edit", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		body := rec.Body.String()
		if !strings.Contains(body, `value="Coffee Maker"`) {
			t.Error("manual name not prefilled in form")
		}
		if !strings.Contains(body, `action="/manuals/`+itoa(m.ID)+`"`) {
			t.Error("edit form action does not target the manual")
		}
		if cc := rec.Header().Get("Cache-Control"); cc != "no-cache, no-store, must-revalidate" {
			t.Errorf("Cache-Control = %q", cc)
		}
	})

	t.Run("unknown id", func(t *testing.T) {
		_, router := newTestServer(t)
		req := httptest.NewRequest(http.MethodGet, "/manuals/9999/edit", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("non-numeric id", func(t *testing.T) {
		_, router := newTestServer(t)
		req := httptest.NewRequest(http.MethodGet, "/manuals/abc/edit", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
}

func TestUpdateManualHandler(t *testing.T) {
	t.Run("rename only", func(t *testing.T) {
		s, router := newTestServer(t)
		data := []byte("%PDF original")
		m := createViaWeb(t, s, router, "Old Name", "original.pdf", data)
		oldFilename := m.Filename

		req := multipartRequest(t, http.MethodPost, "/manuals/"+itoa(m.ID),
			map[string]string{"name": "New Name"},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303; body = %s", rec.Code, rec.Body.String())
		}
		got, err := GetManual(s.db, m.ID)
		if err != nil {
			t.Fatalf("GetManual: %v", err)
		}
		if got.Name != "New Name" {
			t.Errorf("Name = %q, want New Name", got.Name)
		}
		if got.Filename != oldFilename {
			t.Errorf("Filename changed without upload: %q -> %q", oldFilename, got.Filename)
		}
		if got.ContentType != m.ContentType || got.Size != m.Size {
			t.Errorf("ContentType/Size changed without upload: %+v", got)
		}
		if _, err := os.Stat(filepath.Join(uploadsDir, oldFilename)); err != nil {
			t.Errorf("original file should still exist: %v", err)
		}
		if got := readStoredFile(t, oldFilename); string(got) != string(data) {
			t.Errorf("stored content changed: %q", got)
		}
	})

	t.Run("replace file", func(t *testing.T) {
		s, router := newTestServer(t)
		oldData := []byte("%PDF old")
		m := createViaWeb(t, s, router, "Replaced", "old.pdf", oldData)
		oldFilename := m.Filename
		newData := []byte("<html>new page</html>")

		req := multipartRequest(t, http.MethodPost, "/manuals/"+itoa(m.ID),
			map[string]string{"name": "Replaced v2"},
			uploadFile{field: "manual_file", name: "new.html", data: newData},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303; body = %s", rec.Code, rec.Body.String())
		}
		got, err := GetManual(s.db, m.ID)
		if err != nil {
			t.Fatalf("GetManual: %v", err)
		}
		if got.Name != "Replaced v2" {
			t.Errorf("Name = %q", got.Name)
		}
		if got.ContentType != "text/html" {
			t.Errorf("ContentType = %q, want text/html", got.ContentType)
		}
		if got.Size != int64(len(newData)) {
			t.Errorf("Size = %d, want %d", got.Size, len(newData))
		}
		if got.Filename == oldFilename || got.Filename == "" {
			t.Errorf("Filename = %q, want a new stored filename", got.Filename)
		}
		if _, err := os.Stat(filepath.Join(uploadsDir, oldFilename)); !os.IsNotExist(err) {
			t.Errorf("old file should be removed, stat err = %v", err)
		}
		if body := readStoredFile(t, got.Filename); string(body) != string(newData) {
			t.Errorf("new stored content = %q, want %q", body, newData)
		}
	})

	t.Run("missing name", func(t *testing.T) {
		s, router := newTestServer(t)
		m := createViaWeb(t, s, router, "Keep Me", "keep.pdf", []byte("%PDF"))

		req := multipartRequest(t, http.MethodPost, "/manuals/"+itoa(m.ID),
			map[string]string{"name": ""},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (form re-render)", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Name is required") {
			t.Error("validation message missing")
		}
		got, err := GetManual(s.db, m.ID)
		if err != nil {
			t.Fatalf("GetManual: %v", err)
		}
		if got.Name != "Keep Me" {
			t.Errorf("Name changed to %q despite validation error", got.Name)
		}
	})

	t.Run("rejected replacement extension", func(t *testing.T) {
		s, router := newTestServer(t)
		m := createViaWeb(t, s, router, "Safe", "safe.pdf", []byte("%PDF"))
		oldFilename := m.Filename

		req := multipartRequest(t, http.MethodPost, "/manuals/"+itoa(m.ID),
			map[string]string{"name": "Safe v2"},
			uploadFile{field: "manual_file", name: "bad.exe", data: []byte("MZ")},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (form re-render)", rec.Code)
		}
		if !strings.Contains(rec.Body.String(), "Only PDF and HTML files are accepted") {
			t.Error("validation message missing")
		}
		got, err := GetManual(s.db, m.ID)
		if err != nil {
			t.Fatalf("GetManual: %v", err)
		}
		if got.Filename != oldFilename || got.Name != "Safe" {
			t.Errorf("record changed despite rejection: %+v", got)
		}
		if _, err := os.Stat(filepath.Join(uploadsDir, oldFilename)); err != nil {
			t.Errorf("old file must survive rejection: %v", err)
		}
	})

	t.Run("unknown id", func(t *testing.T) {
		_, router := newTestServer(t)
		req := multipartRequest(t, http.MethodPost, "/manuals/9999",
			map[string]string{"name": "Ghost"},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("non-numeric id", func(t *testing.T) {
		_, router := newTestServer(t)
		req := multipartRequest(t, http.MethodPost, "/manuals/abc",
			map[string]string{"name": "Ghost"},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("non-multipart body", func(t *testing.T) {
		s, router := newTestServer(t)
		m := createViaWeb(t, s, router, "Urlencoded", "u.pdf", []byte("%PDF"))

		req := httptest.NewRequest(http.MethodPost, "/manuals/"+itoa(m.ID), strings.NewReader("name=x"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
	})
}

func TestDeleteManualHandler(t *testing.T) {
	t.Run("removes record and file", func(t *testing.T) {
		s, router := newTestServer(t)
		m := createViaWeb(t, s, router, "Delete Me", "delete.pdf", []byte("%PDF"))

		req := multipartRequest(t, http.MethodPost, "/manuals/"+itoa(m.ID)+"/delete", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", rec.Code)
		}
		if _, err := GetManual(s.db, m.ID); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("record still present, err = %v", err)
		}
		if _, err := os.Stat(filepath.Join(uploadsDir, m.Filename)); !os.IsNotExist(err) {
			t.Errorf("file should be removed, stat err = %v", err)
		}
	})

	t.Run("record without file", func(t *testing.T) {
		s, router := newTestServer(t)
		m := seedManual(t, s.db, Manual{Name: "No File", ContentType: "application/pdf", Size: 1})

		req := multipartRequest(t, http.MethodPost, "/manuals/"+itoa(m.ID)+"/delete", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusSeeOther {
			t.Fatalf("status = %d, want 303", rec.Code)
		}
		if _, err := GetManual(s.db, m.ID); !errors.Is(err, sql.ErrNoRows) {
			t.Errorf("record still present, err = %v", err)
		}
		// The uploads directory itself must survive.
		if fi, err := os.Stat(uploadsDir); err != nil || !fi.IsDir() {
			t.Errorf("uploads dir damaged: %v", err)
		}
	})

	t.Run("unknown id", func(t *testing.T) {
		_, router := newTestServer(t)
		req := multipartRequest(t, http.MethodPost, "/manuals/9999/delete", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("non-numeric id", func(t *testing.T) {
		_, router := newTestServer(t)
		req := multipartRequest(t, http.MethodPost, "/manuals/abc/delete", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
}

func TestServeManualHandler(t *testing.T) {
	t.Run("pdf inline", func(t *testing.T) {
		s, router := newTestServer(t)
		data := []byte("%PDF-1.4 served")
		m := createViaWeb(t, s, router, "Serve PDF", "serve.pdf", data)

		req := httptest.NewRequest(http.MethodGet, "/manuals/"+itoa(m.ID)+"/view", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/pdf" {
			t.Errorf("Content-Type = %q, want application/pdf", ct)
		}
		if cd := rec.Header().Get("Content-Disposition"); cd != "inline" {
			t.Errorf("Content-Disposition = %q, want inline", cd)
		}
		if got := rec.Body.Bytes(); string(got) != string(data) {
			t.Errorf("body = %q, want %q", got, data)
		}
	})

	t.Run("html inline", func(t *testing.T) {
		s, router := newTestServer(t)
		data := []byte("<html>served</html>")
		m := createViaWeb(t, s, router, "Serve HTML", "serve.html", data)

		req := httptest.NewRequest(http.MethodGet, "/manuals/"+itoa(m.ID)+"/view", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "text/html" {
			t.Errorf("Content-Type = %q, want text/html", ct)
		}
		if got := rec.Body.Bytes(); string(got) != string(data) {
			t.Errorf("body = %q, want %q", got, data)
		}
	})

	t.Run("unknown id", func(t *testing.T) {
		_, router := newTestServer(t)
		req := httptest.NewRequest(http.MethodGet, "/manuals/9999/view", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("non-numeric id", func(t *testing.T) {
		_, router := newTestServer(t)
		req := httptest.NewRequest(http.MethodGet, "/manuals/abc/view", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("file missing on disk", func(t *testing.T) {
		s, router := newTestServer(t)
		m := seedManual(t, s.db, Manual{Name: "Vanished", Filename: "does-not-exist.pdf.gz", ContentType: "application/pdf", Size: 1})

		req := httptest.NewRequest(http.MethodGet, "/manuals/"+itoa(m.ID)+"/view", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("file not gzip", func(t *testing.T) {
		s, router := newTestServer(t)
		m := seedManual(t, s.db, Manual{Name: "Corrupt", Filename: "", ContentType: "application/pdf", Size: 1})
		corrupt := "not-gzip-data"
		if err := os.WriteFile(filepath.Join(uploadsDir, "corrupt.pdf.gz"), []byte(corrupt), 0o644); err != nil {
			t.Fatalf("write corrupt file: %v", err)
		}
		t.Cleanup(func() { _ = os.Remove(filepath.Join(uploadsDir, "corrupt.pdf.gz")) })
		if err := UpdateManualFilename(s.db, m.ID, "corrupt.pdf.gz"); err != nil {
			t.Fatalf("UpdateManualFilename: %v", err)
		}

		req := httptest.NewRequest(http.MethodGet, "/manuals/"+itoa(m.ID)+"/view", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404 for non-gzip content", rec.Code)
		}
	})

	t.Run("empty filename", func(t *testing.T) {
		s, router := newTestServer(t)
		m := seedManual(t, s.db, Manual{Name: "Never Uploaded", Filename: "", ContentType: "application/pdf", Size: 1})

		req := httptest.NewRequest(http.MethodGet, "/manuals/"+itoa(m.ID)+"/view", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
}

func TestDownloadManualHandler(t *testing.T) {
	t.Run("pdf attachment", func(t *testing.T) {
		s, router := newTestServer(t)
		data := []byte("%PDF-1.4 download")
		m := createViaWeb(t, s, router, "Download PDF", "dl.pdf", data)

		req := httptest.NewRequest(http.MethodGet, "/manuals/"+itoa(m.ID)+"/raw", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if ct := rec.Header().Get("Content-Type"); ct != "application/pdf" {
			t.Errorf("Content-Type = %q", ct)
		}
		want := `attachment; filename="Download PDF.pdf"`
		if cd := rec.Header().Get("Content-Disposition"); cd != want {
			t.Errorf("Content-Disposition = %q, want %q", cd, want)
		}
		if got := rec.Body.Bytes(); string(got) != string(data) {
			t.Errorf("body = %q, want %q", got, data)
		}
	})

	t.Run("html attachment", func(t *testing.T) {
		s, router := newTestServer(t)
		m := createViaWeb(t, s, router, "Download HTML", "dl.html", []byte("<html>dl</html>"))

		req := httptest.NewRequest(http.MethodGet, "/manuals/"+itoa(m.ID)+"/raw", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		want := `attachment; filename="Download HTML.html"`
		if cd := rec.Header().Get("Content-Disposition"); cd != want {
			t.Errorf("Content-Disposition = %q, want %q", cd, want)
		}
	})

	t.Run("unknown content type gets no extra extension", func(t *testing.T) {
		s, router := newTestServer(t)
		m := seedManual(t, s.db, Manual{Name: "Blob", Filename: "", ContentType: "application/octet-stream", Size: 1})
		mustStoreFile(t, s.db, m.ID, "blob.bin", []byte("bytes"))

		req := httptest.NewRequest(http.MethodGet, "/manuals/"+itoa(m.ID)+"/raw", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		want := `attachment; filename="Blob"`
		if cd := rec.Header().Get("Content-Disposition"); cd != want {
			t.Errorf("Content-Disposition = %q, want %q", cd, want)
		}
	})

	t.Run("header injection attempts are sanitized", func(t *testing.T) {
		s, router := newTestServer(t)
		rawName := "My \"Report\"\r\nX-Injected: yes"
		m := seedManual(t, s.db, Manual{Name: rawName, Filename: "", ContentType: "application/pdf", Size: 1})
		mustStoreFile(t, s.db, m.ID, "report.pdf", []byte("%PDF"))

		req := httptest.NewRequest(http.MethodGet, "/manuals/"+itoa(m.ID)+"/raw", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		cd := rec.Header().Get("Content-Disposition")
		if strings.ContainsAny(cd, "\r\n\x00") {
			t.Errorf("header contains CR/LF/NUL: %q", cd)
		}
		if strings.Contains(cd, "\"") && !strings.HasPrefix(cd, `attachment; filename="`) {
			t.Errorf("unexpected quote placement: %q", cd)
		}
		if !strings.Contains(cd, "My 'Report'") {
			t.Errorf("sanitized name missing from %q", cd)
		}
	})

	t.Run("unknown id", func(t *testing.T) {
		_, router := newTestServer(t)
		req := httptest.NewRequest(http.MethodGet, "/manuals/9999/raw", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("non-numeric id", func(t *testing.T) {
		_, router := newTestServer(t)
		req := httptest.NewRequest(http.MethodGet, "/manuals/abc/raw", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})

	t.Run("file missing on disk", func(t *testing.T) {
		s, router := newTestServer(t)
		m := seedManual(t, s.db, Manual{Name: "Gone", Filename: "gone.pdf.gz", ContentType: "application/pdf", Size: 1})

		req := httptest.NewRequest(http.MethodGet, "/manuals/"+itoa(m.ID)+"/raw", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
}

func TestSanitizeHeaderValue(t *testing.T) {
	tests := []struct {
		name string
		in   string
		want string
	}{
		{"plain", "manual.pdf", "manual.pdf"},
		{"strips CR", "a\rb", "ab"},
		{"strips LF", "a\nb", "ab"},
		{"strips CRLF injection", "a\r\nX-Evil: 1", "aX-Evil: 1"},
		{"strips NUL", "a\x00b", "ab"},
		{"replaces double quote", `say "hi"`, "say 'hi'"},
		{"combined payload", "a\"\r\n\x00b", "a'b"},
		{"single quote untouched", "it's fine", "it's fine"},
		{"backslash untouched", `a\b`, `a\b`},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			if got := sanitizeHeaderValue(tt.in); got != tt.want {
				t.Errorf("sanitizeHeaderValue(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}

func assertNoManuals(t *testing.T, s *server) {
	t.Helper()
	list, err := GetAllManuals(s.db)
	if err != nil {
		t.Fatalf("GetAllManuals: %v", err)
	}
	if len(list) != 0 {
		t.Errorf("expected no manuals, got %d", len(list))
	}
}
