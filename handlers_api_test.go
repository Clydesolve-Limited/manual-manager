package main

import (
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func decodeJSON(t *testing.T, rec *httptest.ResponseRecorder, v interface{}) {
	t.Helper()
	if ct := rec.Header().Get("Content-Type"); ct != "application/json" {
		t.Errorf("Content-Type = %q, want application/json", ct)
	}
	if err := json.NewDecoder(rec.Body).Decode(v); err != nil {
		t.Fatalf("decode JSON body %q: %v", rec.Body.String(), err)
	}
}

func decodeError(t *testing.T, rec *httptest.ResponseRecorder, wantMsg string) {
	t.Helper()
	var body map[string]string
	decodeJSON(t, rec, &body)
	if msg, ok := body["error"]; !ok {
		t.Errorf("body has no %q key: %v", "error", body)
	} else if msg != wantMsg {
		t.Errorf("error = %q, want %q", msg, wantMsg)
	}
	if len(body) != 1 {
		t.Errorf("error body has extra keys: %v", body)
	}
}

func TestAPIListManuals(t *testing.T) {
	// Fixed 2026-11-25: an empty list now serialises as [] — the handler
	// substitutes an empty slice for GetAllManuals' nil result.
	t.Run("empty list is []", func(t *testing.T) {
		_, router := newTestServer(t)
		req := httptest.NewRequest(http.MethodGet, "/api/manuals/", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		if got := strings.TrimSpace(rec.Body.String()); got != "[]" {
			t.Errorf("body = %q, want []", got)
		}
	})

	t.Run("db error returns 500", func(t *testing.T) {
		s, router := newTestServer(t)
		s.db.Close()

		req := httptest.NewRequest(http.MethodGet, "/api/manuals/", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusInternalServerError {
			t.Fatalf("status = %d, want 500", rec.Code)
		}
		decodeError(t, rec, "Failed to fetch manuals")
	})

	t.Run("returns all manuals as objects", func(t *testing.T) {
		s, router := newTestServer(t)
		seedManual(t, s.db, Manual{Name: "Alpha", Filename: "a.pdf.gz", ContentType: "application/pdf", Size: 11})
		seedManual(t, s.db, Manual{Name: "Beta", Filename: "b.html.gz", ContentType: "text/html", Size: 22})

		req := httptest.NewRequest(http.MethodGet, "/api/manuals/", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var list []Manual
		decodeJSON(t, rec, &list)
		if len(list) != 2 {
			t.Fatalf("len(list) = %d, want 2", len(list))
		}
		names := map[string]bool{}
		for _, m := range list {
			names[m.Name] = true
		}
		if !names["Alpha"] || !names["Beta"] {
			t.Errorf("unexpected names: %v", names)
		}
	})
}

func TestAPIListManualsFieldNames(t *testing.T) {
	s, router := newTestServer(t)
	seedManual(t, s.db, Manual{Name: "Shape", Filename: "s.pdf.gz", ContentType: "application/pdf", Size: 3})

	req := httptest.NewRequest(http.MethodGet, "/api/manuals/", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	var list []map[string]json.RawMessage
	decodeJSON(t, rec, &list)
	if len(list) != 1 {
		t.Fatalf("len = %d, want 1", len(list))
	}
	for _, key := range []string{"id", "name", "filename", "content_type", "size", "created_at", "updated_at"} {
		if _, ok := list[0][key]; !ok {
			t.Errorf("missing JSON field %q", key)
		}
	}
}

func TestAPICreateManual(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		s, router := newTestServer(t)
		data := []byte("%PDF api create")

		req := multipartRequest(t, http.MethodPost, "/api/manuals/",
			map[string]string{"name": "API Washer"},
			uploadFile{field: "manual_file", name: "api washer.pdf", data: data},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusCreated {
			t.Fatalf("status = %d, want 201; body = %s", rec.Code, rec.Body.String())
		}
		var created Manual
		decodeJSON(t, rec, &created)
		if created.ID <= 0 {
			t.Errorf("id = %d, want > 0", created.ID)
		}
		if _, err := GetManual(s.db, created.ID); err != nil {
			t.Errorf("record not persisted: %v", err)
		}
		if created.Name != "API Washer" {
			t.Errorf("name = %q", created.Name)
		}
		if created.ContentType != "application/pdf" {
			t.Errorf("content_type = %q", created.ContentType)
		}
		if created.Size != int64(len(data)) {
			t.Errorf("size = %d, want %d", created.Size, len(data))
		}
		pattern := regexp.MustCompile(`^` + itoa(created.ID) + `_[0-9]{14}_api-washer\.pdf\.gz$`)
		if !pattern.MatchString(created.Filename) {
			t.Errorf("filename = %q, want pattern %s", created.Filename, pattern)
		}
		if created.CreatedAt.IsZero() || created.UpdatedAt.IsZero() {
			t.Errorf("timestamps not populated: %+v", created)
		}
		if got := readStoredFile(t, created.Filename); string(got) != string(data) {
			t.Errorf("stored content = %q, want %q", got, data)
		}
	})

	t.Run("missing name", func(t *testing.T) {
		s, router := newTestServer(t)
		req := multipartRequest(t, http.MethodPost, "/api/manuals/",
			map[string]string{"name": ""},
			uploadFile{field: "manual_file", name: "x.pdf", data: []byte("x")},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		decodeError(t, rec, "Name is required")
		assertNoManuals(t, s)
	})

	t.Run("missing file", func(t *testing.T) {
		s, router := newTestServer(t)
		req := multipartRequest(t, http.MethodPost, "/api/manuals/",
			map[string]string{"name": "No File"},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		decodeError(t, rec, "Please select a file")
		assertNoManuals(t, s)
	})

	t.Run("rejected extension", func(t *testing.T) {
		s, router := newTestServer(t)
		req := multipartRequest(t, http.MethodPost, "/api/manuals/",
			map[string]string{"name": "Exe"},
			uploadFile{field: "manual_file", name: "payload.exe", data: []byte("MZ")},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		decodeError(t, rec, "Only PDF and HTML files are accepted")
		assertNoManuals(t, s)
	})

	t.Run("non-multipart body", func(t *testing.T) {
		s, router := newTestServer(t)
		req := httptest.NewRequest(http.MethodPost, "/api/manuals/", strings.NewReader("name=x"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		decodeError(t, rec, "Failed to parse form")
		assertNoManuals(t, s)
	})
}

func TestAPIGetManual(t *testing.T) {
	t.Run("success", func(t *testing.T) {
		s, router := newTestServer(t)
		m := seedManual(t, s.db, Manual{Name: "Fetched", Filename: "f.pdf.gz", ContentType: "application/pdf", Size: 42})

		req := httptest.NewRequest(http.MethodGet, "/api/manuals/"+itoa(m.ID)+"/", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}
		var got Manual
		decodeJSON(t, rec, &got)
		if got.ID != m.ID || got.Name != "Fetched" || got.Filename != "f.pdf.gz" ||
			got.ContentType != "application/pdf" || got.Size != 42 {
			t.Errorf("mismatch: %+v", got)
		}
	})

	t.Run("unknown id", func(t *testing.T) {
		_, router := newTestServer(t)
		req := httptest.NewRequest(http.MethodGet, "/api/manuals/9999/", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
		decodeError(t, rec, "Manual not found")
	})

	// Fixed 2026-11-25: a non-numeric id now returns the JSON {"error": ...}
	// shape used by every other API failure, not chi's plain-text 404.
	t.Run("non-numeric id returns JSON 404", func(t *testing.T) {
		_, router := newTestServer(t)
		req := httptest.NewRequest(http.MethodGet, "/api/manuals/abc/", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
		// decodeError also asserts Content-Type: application/json.
		decodeError(t, rec, "Manual not found")
	})
}

func TestAPIUpdateManual(t *testing.T) {
	t.Run("rename only", func(t *testing.T) {
		s, router := newTestServer(t)
		m := createViaAPI(t, s, router, "API Old", "api-old.pdf", []byte("%PDF api"))
		oldFilename := m.Filename

		req := multipartRequest(t, http.MethodPut, "/api/manuals/"+itoa(m.ID)+"/",
			map[string]string{"name": "API New"},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		var got Manual
		decodeJSON(t, rec, &got)
		if got.Name != "API New" {
			t.Errorf("name = %q, want API New", got.Name)
		}
		if got.Filename != oldFilename {
			t.Errorf("filename changed without upload: %q -> %q", oldFilename, got.Filename)
		}
	})

	t.Run("replace file", func(t *testing.T) {
		s, router := newTestServer(t)
		m := createViaAPI(t, s, router, "API Replace", "api-old.pdf", []byte("%PDF old"))
		oldFilename := m.Filename
		newData := []byte("<html>api new</html>")

		req := multipartRequest(t, http.MethodPut, "/api/manuals/"+itoa(m.ID)+"/",
			map[string]string{"name": "API Replace v2"},
			uploadFile{field: "manual_file", name: "api-new.htm", data: newData},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200; body = %s", rec.Code, rec.Body.String())
		}
		var got Manual
		decodeJSON(t, rec, &got)
		if got.Name != "API Replace v2" {
			t.Errorf("name = %q", got.Name)
		}
		if got.ContentType != "text/html" {
			t.Errorf("content_type = %q, want text/html", got.ContentType)
		}
		if got.Size != int64(len(newData)) {
			t.Errorf("size = %d, want %d", got.Size, len(newData))
		}
		if got.Filename == oldFilename || got.Filename == "" {
			t.Errorf("filename = %q, want new stored name", got.Filename)
		}
		if _, err := os.Stat(filepath.Join(uploadsDir, oldFilename)); !os.IsNotExist(err) {
			t.Errorf("old file should be removed, err = %v", err)
		}
		if body := readStoredFile(t, got.Filename); string(body) != string(newData) {
			t.Errorf("stored content = %q, want %q", body, newData)
		}
	})

	t.Run("missing name", func(t *testing.T) {
		s, router := newTestServer(t)
		m := createViaAPI(t, s, router, "API Keep", "api-keep.pdf", []byte("%PDF"))

		req := multipartRequest(t, http.MethodPut, "/api/manuals/"+itoa(m.ID)+"/",
			map[string]string{"name": ""},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		decodeError(t, rec, "Name is required")

		got, err := GetManual(s.db, m.ID)
		if err != nil {
			t.Fatalf("GetManual: %v", err)
		}
		if got.Name != "API Keep" {
			t.Errorf("name changed despite validation error: %q", got.Name)
		}
	})

	t.Run("rejected replacement extension", func(t *testing.T) {
		s, router := newTestServer(t)
		m := createViaAPI(t, s, router, "API Safe", "api-safe.pdf", []byte("%PDF"))
		oldFilename := m.Filename

		req := multipartRequest(t, http.MethodPut, "/api/manuals/"+itoa(m.ID)+"/",
			map[string]string{"name": "API Safe v2"},
			uploadFile{field: "manual_file", name: "api-bad.exe", data: []byte("MZ")},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		decodeError(t, rec, "Only PDF and HTML files are accepted")

		got, err := GetManual(s.db, m.ID)
		if err != nil {
			t.Fatalf("GetManual: %v", err)
		}
		if got.Filename != oldFilename || got.Name != "API Safe" {
			t.Errorf("record changed despite rejection: %+v", got)
		}
	})

	t.Run("unknown id", func(t *testing.T) {
		_, router := newTestServer(t)
		req := multipartRequest(t, http.MethodPut, "/api/manuals/9999/",
			map[string]string{"name": "Ghost"},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
		decodeError(t, rec, "Manual not found")
	})

	t.Run("non-numeric id", func(t *testing.T) {
		_, router := newTestServer(t)
		req := multipartRequest(t, http.MethodPut, "/api/manuals/abc/",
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
		m := createViaAPI(t, s, router, "API Urlencoded", "api-u.pdf", []byte("%PDF"))

		req := httptest.NewRequest(http.MethodPut, "/api/manuals/"+itoa(m.ID)+"/", strings.NewReader("name=x"))
		req.Header.Set("Content-Type", "application/x-www-form-urlencoded")
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}
		decodeError(t, rec, "Failed to parse form")
	})
}

func TestAPIDeleteManual(t *testing.T) {
	t.Run("removes record and file", func(t *testing.T) {
		s, router := newTestServer(t)
		m := createViaAPI(t, s, router, "API Delete", "api-del.pdf", []byte("%PDF"))

		req := multipartRequest(t, http.MethodDelete, "/api/manuals/"+itoa(m.ID)+"/", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204", rec.Code)
		}
		if rec.Body.Len() != 0 {
			t.Errorf("body = %q, want empty", rec.Body.String())
		}
		if _, err := GetManual(s.db, m.ID); err == nil {
			t.Error("record still present after delete")
		}
		if _, err := os.Stat(filepath.Join(uploadsDir, m.Filename)); !os.IsNotExist(err) {
			t.Errorf("file should be removed, err = %v", err)
		}
	})

	t.Run("unknown id", func(t *testing.T) {
		_, router := newTestServer(t)
		req := multipartRequest(t, http.MethodDelete, "/api/manuals/9999/", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
		decodeError(t, rec, "Manual not found")
	})

	t.Run("non-numeric id", func(t *testing.T) {
		_, router := newTestServer(t)
		req := multipartRequest(t, http.MethodDelete, "/api/manuals/abc/", nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}
	})
}

// createViaAPI performs a successful multipart POST to /api/manuals/ through
// the router and returns the stored record.
func createViaAPI(t *testing.T, s *server, router http.Handler, name, fname string, data []byte) Manual {
	t.Helper()
	req := multipartRequest(t, http.MethodPost, "/api/manuals/",
		map[string]string{"name": name},
		uploadFile{field: "manual_file", name: fname, data: data},
	)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusCreated {
		t.Fatalf("create %q: status = %d, body = %s", name, rec.Code, rec.Body.String())
	}
	var m Manual
	decodeJSON(t, rec, &m)
	return m
}
