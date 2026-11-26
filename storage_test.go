package main

import (
	"net/http"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func TestSaveManualFileGzipRoundTrip(t *testing.T) {
	db := newTestDB(t)
	data := []byte("%PDF-1.4 binary content\r\nwith  newlines\n\x00\x01\x02")

	id, err := CreateManual(db, &Manual{Name: "Round Trip", ContentType: "application/pdf", Size: int64(len(data))})
	if err != nil {
		t.Fatalf("CreateManual: %v", err)
	}

	filename := mustStoreFile(t, db, id, "Round Trip Manual.pdf", data)

	pattern := regexp.MustCompile(`^` + itoa(id) + `_[0-9]{14}_round-trip-manual\.pdf\.gz$`)
	if !pattern.MatchString(filename) {
		t.Errorf("Filename = %q, want pattern %s", filename, pattern)
	}

	if _, err := os.Stat(filepath.Join(uploadsDir, filename)); err != nil {
		t.Fatalf("stored file missing: %v", err)
	}

	if got := readStoredFile(t, filename); string(got) != string(data) {
		t.Errorf("gunzipped content = %q, want %q", got, data)
	}

	m, err := GetManual(db, id)
	if err != nil {
		t.Fatalf("GetManual: %v", err)
	}
	if m.Filename != filename {
		t.Errorf("DB Filename = %q, want %q", m.Filename, filename)
	}
	if m.Name != "Round Trip" || m.ContentType != "application/pdf" || m.Size != int64(len(data)) {
		t.Errorf("saveManualFile changed other fields: %+v", m)
	}
}

func TestSaveManualFileStoredFilename(t *testing.T) {
	tests := []struct {
		name       string
		uploadName string
		wantSuffix string // regexp for everything after "<id>_<timestamp>_"
	}{
		{"spaces lowercased", "My Manual.pdf", `my-manual\.pdf\.gz`},
		{"dots become hyphens", "v1.2.manual.pdf", `v1-2-manual\.pdf\.gz`},
		{"no extension", "README", `readme\.gz`},
		{"html extension", "notes.html", `notes\.html\.gz`},
		{"htm extension", "Ünïcödé Notes.htm", `unicode-notes\.htm\.gz`},
		{"base lowercased, extension case preserved", "Manual.PDF", `manual\.PDF\.gz`},
		{"underscores kept", "a-b_c.pdf", `a-b_c\.pdf\.gz`},
		{"traversal collapsed", "../../evil.pdf", `evil\.pdf\.gz`},
	}
	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			db := newTestDB(t)
			id, err := CreateManual(db, &Manual{Name: "x", ContentType: "application/pdf", Size: 1})
			if err != nil {
				t.Fatalf("CreateManual: %v", err)
			}

			filename := mustStoreFile(t, db, id, tc.uploadName, []byte("payload"))

			pattern := regexp.MustCompile(`^` + itoa(id) + `_[0-9]{14}_` + tc.wantSuffix + `$`)
			if !pattern.MatchString(filename) {
				t.Errorf("Filename = %q, want pattern %s", filename, pattern)
			}
			if got := readStoredFile(t, filename); string(got) != "payload" {
				t.Errorf("gunzipped content = %q, want %q", got, "payload")
			}
		})
	}
}

// The slug step strips separators from the basename, but this pins the
// guarantee that an attacker-controlled filename cannot make saveManualFile
// write outside uploads/ or leave path separators in the stored name.
func TestSaveManualFileNeverEscapesUploadsDir(t *testing.T) {
	db := newTestDB(t)
	before := dirEntries(t, ".")

	id, err := CreateManual(db, &Manual{Name: "Traversal", ContentType: "application/pdf", Size: 1})
	if err != nil {
		t.Fatalf("CreateManual: %v", err)
	}

	filename := mustStoreFile(t, db, id, "../../../etc/passwd.pdf", []byte("x"))

	if strings.ContainsAny(filename, `/\`) || strings.Contains(filename, "..") {
		t.Errorf("stored filename contains path elements: %q", filename)
	}
	if _, err := os.Stat(filepath.Join(uploadsDir, filename)); err != nil {
		t.Errorf("file not under uploads/: %v", err)
	}

	for name := range dirEntries(t, ".") {
		if !before[name] {
			t.Errorf("unexpected new entry in package dir: %q", name)
		}
	}
}

// Fixed 2026-11-25: saveManualFile now fails when the record does not exist
// (a zero-row UPDATE is an error) and removes the file it just wrote, so a
// failed save leaves no orphaned file behind. This test pins that fix.
func TestSaveManualFileWithMissingRecordFailsAndCleansUp(t *testing.T) {
	db := newTestDB(t)
	trackUploads(t)
	before := listUploads(t)

	req := multipartRequest(t, http.MethodPost, "/", nil, uploadFile{
		field: "manual_file",
		name:  "orphan.pdf",
		data:  []byte("orphaned"),
	})
	if err := req.ParseMultipartForm(1 << 20); err != nil {
		t.Fatalf("parse multipart: %v", err)
	}
	fh := req.MultipartForm.File["manual_file"][0]

	if _, err := saveManualFile(db, 4242, fh); err == nil {
		t.Fatal("saveManualFile with missing record: want error, got nil")
	}

	for name := range listUploads(t) {
		if !before[name] {
			t.Errorf("no file should be written for a missing record, found %q", name)
		}
	}
	if _, err := GetManual(db, 4242); err == nil {
		t.Error("record unexpectedly exists")
	}
}

func dirEntries(t *testing.T, dir string) map[string]bool {
	t.Helper()
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatalf("read dir %q: %v", dir, err)
	}
	names := make(map[string]bool, len(entries))
	for _, e := range entries {
		names[e.Name()] = true
	}
	return names
}
