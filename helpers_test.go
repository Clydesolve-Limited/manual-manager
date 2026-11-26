package main

import (
	"bytes"
	"compress/gzip"
	"database/sql"
	"html/template"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strconv"
	"testing"
)

// itoa keeps URL construction in tests readable.
func itoa(i int) string { return strconv.Itoa(i) }

// uploadsDir is where production code stores uploaded files. saveManualFile
// hardcodes filepath.Join("uploads", ...), so tests run from the package
// directory (go test default) and must clean up anything they create there.
const uploadsDir = "uploads"

// newTestServer builds a server with a temp-dir database and the real
// templates (parsed CWD-relative, so tests must run from the package dir),
// and uses the REAL router from newRouter — the same one main() serves.
// It also snapshots uploads/ and removes files created by the test.
func newTestServer(t *testing.T) (*server, http.Handler) {
	t.Helper()

	trackUploads(t)

	db, err := InitDB(filepath.Join(t.TempDir(), "test.db"))
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { db.Close() })

	// main() creates uploads/ at startup; mirror that here so the tests do
	// not depend on a pre-existing directory in the working tree.
	if err := os.MkdirAll(uploadsDir, 0o755); err != nil {
		t.Fatalf("mkdir uploads: %v", err)
	}

	tmpl, err := template.ParseGlob("templates/*.html")
	if err != nil {
		t.Fatalf("parse templates: %v", err)
	}

	s := &server{db: db, templates: tmpl}
	return s, newRouter(s)
}

// trackUploads records the contents of uploads/ before the test and removes
// any files the test created afterwards. Tests in a package run sequentially
// (no t.Parallel), so the snapshot cannot race with another test.
func trackUploads(t *testing.T) {
	t.Helper()
	before := listUploads(t)
	t.Cleanup(func() {
		for name := range listUploads(t) {
			if !before[name] {
				_ = os.Remove(filepath.Join(uploadsDir, name))
			}
		}
	})
}

func listUploads(t *testing.T) map[string]bool {
	t.Helper()
	entries, err := os.ReadDir(uploadsDir)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]bool{}
		}
		t.Fatalf("read uploads dir: %v", err)
	}
	names := make(map[string]bool, len(entries))
	for _, e := range entries {
		names[e.Name()] = true
	}
	return names
}

// uploadFile describes one file part in a multipart request.
type uploadFile struct {
	field string
	name  string // filename presented to the server
	data  []byte
}

// multipartRequest builds a real multipart/form-data request.
func multipartRequest(t *testing.T, method, target string, fields map[string]string, files ...uploadFile) *http.Request {
	t.Helper()

	var buf bytes.Buffer
	w := multipart.NewWriter(&buf)
	for k, v := range fields {
		if err := w.WriteField(k, v); err != nil {
			t.Fatalf("write field %q: %v", k, err)
		}
	}
	for _, f := range files {
		fw, err := w.CreateFormFile(f.field, f.name)
		if err != nil {
			t.Fatalf("create file field %q: %v", f.field, err)
		}
		if _, err := fw.Write(f.data); err != nil {
			t.Fatalf("write file %q: %v", f.name, err)
		}
	}
	if err := w.Close(); err != nil {
		t.Fatalf("close multipart writer: %v", err)
	}

	req := httptest.NewRequest(method, target, &buf)
	req.Header.Set("Content-Type", w.FormDataContentType())
	return req
}

// seedManual inserts a manual row directly and returns it with its assigned ID.
func seedManual(t *testing.T, db *sql.DB, m Manual) Manual {
	t.Helper()
	id, err := CreateManual(db, &m)
	if err != nil {
		t.Fatalf("seed manual: %v", err)
	}
	got, err := GetManual(db, id)
	if err != nil {
		t.Fatalf("read back seeded manual: %v", err)
	}
	return *got
}

// mustStoreFile runs saveManualFile for the given manual using an in-memory
// multipart file, then returns the stored (gzipped) filename.
func mustStoreFile(t *testing.T, db *sql.DB, id int, filename string, data []byte) string {
	t.Helper()
	req := multipartRequest(t, http.MethodPost, "/", nil, uploadFile{
		field: "manual_file",
		name:  filename,
		data:  data,
	})
	if err := req.ParseMultipartForm(1 << 20); err != nil {
		t.Fatalf("parse multipart: %v", err)
	}
	fh := req.MultipartForm.File["manual_file"][0]
	if _, err := saveManualFile(db, id, fh); err != nil {
		t.Fatalf("saveManualFile: %v", err)
	}
	got, err := GetManual(db, id)
	if err != nil {
		t.Fatalf("get manual: %v", err)
	}
	return got.Filename
}

// readStoredFile gunzips a file from uploads/ and returns its contents.
func readStoredFile(t *testing.T, name string) []byte {
	t.Helper()
	f, err := os.Open(filepath.Join(uploadsDir, name))
	if err != nil {
		t.Fatalf("open stored file %q: %v", name, err)
	}
	defer f.Close()
	gz, err := gzip.NewReader(f)
	if err != nil {
		t.Fatalf("gzip.NewReader(%q): %v", name, err)
	}
	defer gz.Close()
	data, err := io.ReadAll(gz)
	if err != nil {
		t.Fatalf("read stored file %q: %v", name, err)
	}
	return data
}
