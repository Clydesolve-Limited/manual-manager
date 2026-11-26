package main

import (
	"database/sql"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// newTestDB opens an InitDB database in a temp dir for model-level tests.
// Some storage tests use it and write into uploads/, so it also tracks that
// directory for cleanup.
func newTestDB(t *testing.T) *sql.DB {
	t.Helper()
	trackUploads(t)
	db, err := InitDB(filepath.Join(t.TempDir(), "models.db"))
	if err != nil {
		t.Fatalf("InitDB: %v", err)
	}
	t.Cleanup(func() { db.Close() })
	return db
}

func TestInitDBCreatesSchema(t *testing.T) {
	db := newTestDB(t)

	var name string
	err := db.QueryRow("SELECT name FROM sqlite_master WHERE type = 'table' AND name = 'manuals'").Scan(&name)
	if err != nil {
		t.Fatalf("manuals table missing: %v", err)
	}

	rows, err := db.Query("PRAGMA table_info(manuals)")
	if err != nil {
		t.Fatalf("table_info: %v", err)
	}
	defer rows.Close()

	wantCols := map[string]string{
		"id":           "INTEGER",
		"name":         "TEXT",
		"filename":     "TEXT",
		"content_type": "TEXT",
		"size":         "INTEGER",
		"created_at":   "TIMESTAMP",
		"updated_at":   "TIMESTAMP",
	}
	gotCols := map[string]string{}
	for rows.Next() {
		var cid int
		var colName, colType string
		var notNull, pk int
		var dflt sql.NullString
		if err := rows.Scan(&cid, &colName, &colType, &notNull, &dflt, &pk); err != nil {
			t.Fatalf("scan table_info: %v", err)
		}
		gotCols[colName] = colType
	}
	if err := rows.Err(); err != nil {
		t.Fatalf("iterate table_info: %v", err)
	}
	for col, typ := range wantCols {
		got, ok := gotCols[col]
		if !ok {
			t.Errorf("missing column %q", col)
			continue
		}
		if got != typ {
			t.Errorf("column %q type = %q, want %q", col, got, typ)
		}
	}
}

func TestInitDBSetsWALMode(t *testing.T) {
	db := newTestDB(t)
	var mode string
	// journal_mode is persistent (stored in the database file), so this is
	// safe regardless of which pooled connection runs the pragma.
	if err := db.QueryRow("PRAGMA journal_mode").Scan(&mode); err != nil {
		t.Fatalf("pragma journal_mode: %v", err)
	}
	if mode != "wal" {
		t.Errorf("journal_mode = %q, want %q", mode, "wal")
	}
}

func TestInitDBRejectsUnreachablePath(t *testing.T) {
	_, err := InitDB(filepath.Join(t.TempDir(), "missing-dir", "nested", "db.sqlite"))
	if err == nil {
		t.Fatal("InitDB succeeded for a path that cannot be created")
	}
}

func TestInitDBIsIdempotent(t *testing.T) {
	path := filepath.Join(t.TempDir(), "idempotent.db")
	db1, err := InitDB(path)
	if err != nil {
		t.Fatalf("first InitDB: %v", err)
	}
	defer db1.Close()

	db2, err := InitDB(path)
	if err != nil {
		t.Fatalf("second InitDB: %v", err)
	}
	defer db2.Close()
}

func TestManualCRUDRoundTrip(t *testing.T) {
	db := newTestDB(t)

	id, err := CreateManual(db, &Manual{
		Name:        "Washing Machine",
		ContentType: "application/pdf",
		Size:        1234,
	})
	if err != nil {
		t.Fatalf("CreateManual: %v", err)
	}
	if id <= 0 {
		t.Fatalf("CreateManual id = %d, want > 0", id)
	}

	got, err := GetManual(db, id)
	if err != nil {
		t.Fatalf("GetManual: %v", err)
	}
	if got.Name != "Washing Machine" {
		t.Errorf("Name = %q, want %q", got.Name, "Washing Machine")
	}
	if got.Filename != "" {
		t.Errorf("Filename = %q, want empty before file upload", got.Filename)
	}
	if got.ContentType != "application/pdf" {
		t.Errorf("ContentType = %q, want application/pdf", got.ContentType)
	}
	if got.Size != 1234 {
		t.Errorf("Size = %d, want 1234", got.Size)
	}
	if got.CreatedAt.IsZero() {
		t.Error("CreatedAt is zero")
	}
	if got.UpdatedAt.IsZero() {
		t.Error("UpdatedAt is zero")
	}

	// Update metadata.
	got.Name = "Washing Machine (rev 2)"
	got.Filename = "1_20260101120000_washing-machine.pdf.gz"
	got.ContentType = "text/html"
	got.Size = 4321
	if err := UpdateManual(db, got); err != nil {
		t.Fatalf("UpdateManual: %v", err)
	}

	updated, err := GetManual(db, id)
	if err != nil {
		t.Fatalf("GetManual after update: %v", err)
	}
	if updated.Name != "Washing Machine (rev 2)" {
		t.Errorf("Name after update = %q", updated.Name)
	}
	if updated.Filename != got.Filename {
		t.Errorf("Filename after update = %q, want %q", updated.Filename, got.Filename)
	}
	if updated.ContentType != "text/html" {
		t.Errorf("ContentType after update = %q", updated.ContentType)
	}
	if updated.Size != 4321 {
		t.Errorf("Size after update = %d, want 4321", updated.Size)
	}
	if updated.ID != id {
		t.Errorf("ID changed by update: %d != %d", updated.ID, id)
	}

	if err := DeleteManual(db, id); err != nil {
		t.Fatalf("DeleteManual: %v", err)
	}
	if _, err := GetManual(db, id); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("GetManual after delete err = %v, want sql.ErrNoRows", err)
	}
}

func TestGetManualMissingID(t *testing.T) {
	db := newTestDB(t)
	if _, err := GetManual(db, 9999); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("GetManual(9999) err = %v, want sql.ErrNoRows", err)
	}
}

func TestDeleteManualMissingIDIsNoOp(t *testing.T) {
	db := newTestDB(t)
	// SQLite DELETE of a nonexistent row is not an error; callers relying on
	// DeleteManual to report "not found" get no signal. Characterized here.
	if err := DeleteManual(db, 9999); err != nil {
		t.Errorf("DeleteManual(9999) err = %v, want nil", err)
	}
}

func TestUpdateManualFilenameOnlyTouchesFilename(t *testing.T) {
	db := newTestDB(t)
	id, err := CreateManual(db, &Manual{Name: "Guide", Filename: "old.gz", ContentType: "application/pdf", Size: 10})
	if err != nil {
		t.Fatalf("CreateManual: %v", err)
	}

	// Age the timestamps so the CURRENT_TIMESTAMP bump is observable even
	// when create and update happen within the same second.
	if _, err := db.Exec("UPDATE manuals SET created_at = '2000-01-01 00:00:00', updated_at = '2000-01-01 00:00:00' WHERE id = ?", id); err != nil {
		t.Fatalf("age rows: %v", err)
	}

	if err := UpdateManualFilename(db, id, "new.gz"); err != nil {
		t.Fatalf("UpdateManualFilename: %v", err)
	}

	got, err := GetManual(db, id)
	if err != nil {
		t.Fatalf("GetManual: %v", err)
	}
	if got.Filename != "new.gz" {
		t.Errorf("Filename = %q, want %q", got.Filename, "new.gz")
	}
	if got.Name != "Guide" || got.Size != 10 || got.ContentType != "application/pdf" {
		t.Errorf("UpdateManualFilename changed other fields: %+v", got)
	}
	if !got.UpdatedAt.After(time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC)) {
		t.Errorf("UpdatedAt = %v, want after 2000-01-01", got.UpdatedAt)
	}
}

func TestGetAllManualsOrderingAndEmpty(t *testing.T) {
	db := newTestDB(t)

	manuals, err := GetAllManuals(db)
	if err != nil {
		t.Fatalf("GetAllManuals on empty db: %v", err)
	}
	if manuals != nil {
		t.Errorf("empty result = %#v, want nil slice", manuals)
	}

	for i, name := range []string{"oldest", "middle", "newest"} {
		id, err := CreateManual(db, &Manual{Name: name, ContentType: "application/pdf", Size: 1})
		if err != nil {
			t.Fatalf("CreateManual(%q): %v", name, err)
		}
		// created_at defaults to CURRENT_TIMESTAMP with second granularity;
		// set distinct values explicitly so DESC ordering is deterministic.
		ts := time.Date(2026, 1, i+1, 0, 0, 0, 0, time.UTC)
		if _, err := db.Exec("UPDATE manuals SET created_at = ? WHERE id = ?", ts.Format("2006-01-02 15:04:05"), id); err != nil {
			t.Fatalf("set created_at: %v", err)
		}
	}

	manuals, err = GetAllManuals(db)
	if err != nil {
		t.Fatalf("GetAllManuals: %v", err)
	}
	if len(manuals) != 3 {
		t.Fatalf("len(manuals) = %d, want 3", len(manuals))
	}
	wantOrder := []string{"newest", "middle", "oldest"}
	for i, m := range manuals {
		if m.Name != wantOrder[i] {
			t.Errorf("manuals[%d].Name = %q, want %q", i, m.Name, wantOrder[i])
		}
	}
}

func TestGetAllManualsFieldsSurviveRoundTrip(t *testing.T) {
	db := newTestDB(t)
	in := Manual{Name: "Dishwasher", Filename: "9_x_dishwasher.html.gz", ContentType: "text/html", Size: 77}
	id, err := CreateManual(db, &in)
	if err != nil {
		t.Fatalf("CreateManual: %v", err)
	}
	list, err := GetAllManuals(db)
	if err != nil {
		t.Fatalf("GetAllManuals: %v", err)
	}
	if len(list) != 1 {
		t.Fatalf("len = %d, want 1", len(list))
	}
	got := list[0]
	if got.ID != id || got.Name != in.Name || got.Filename != in.Filename ||
		got.ContentType != in.ContentType || got.Size != in.Size {
		t.Errorf("round trip mismatch: got %+v, want ID=%d %+v", got, id, in)
	}
}
