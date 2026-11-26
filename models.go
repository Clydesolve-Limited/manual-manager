package main

import (
	"database/sql"
	"fmt"
	"time"

	_ "modernc.org/sqlite"
)

// Manual represents a single manual with its file metadata
type Manual struct {
	ID          int       `json:"id"`
	Name        string    `json:"name"`
	Filename    string    `json:"filename"`
	ContentType string    `json:"content_type"`
	Size        int64     `json:"size"`
	CreatedAt   time.Time `json:"created_at"`
	UpdatedAt   time.Time `json:"updated_at"`
}

// FormData holds data passed to the form template
type FormData struct {
	Manual *Manual
	Error  string
	IsEdit bool
}

// IndexData holds data passed to the index template
type IndexData struct {
	Manuals []Manual
}

func InitDB(dbPath string) (*sql.DB, error) {
	db, err := sql.Open("sqlite", dbPath)
	if err != nil {
		return nil, fmt.Errorf("opening database: %w", err)
	}

	// SQLite performance pragmas
	if _, err := db.Exec("PRAGMA journal_mode=WAL"); err != nil {
		return nil, fmt.Errorf("setting WAL mode: %w", err)
	}
	if _, err := db.Exec("PRAGMA foreign_keys=ON"); err != nil {
		return nil, fmt.Errorf("enabling foreign keys: %w", err)
	}
	if _, err := db.Exec("PRAGMA busy_timeout=5000"); err != nil {
		return nil, fmt.Errorf("setting busy timeout: %w", err)
	}

	if err := db.Ping(); err != nil {
		return nil, fmt.Errorf("pinging database: %w", err)
	}

	// Create tables — SQLite creates the file automatically on first connection
	_, err = db.Exec(`
		CREATE TABLE IF NOT EXISTS manuals (
			id INTEGER PRIMARY KEY,
			name TEXT NOT NULL,
			filename TEXT NOT NULL,
			content_type TEXT NOT NULL,
			size INTEGER NOT NULL,
			created_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP,
			updated_at TIMESTAMP DEFAULT CURRENT_TIMESTAMP
		)
	`)
	if err != nil {
		return nil, fmt.Errorf("creating tables: %w", err)
	}

	return db, nil
}

// GetAllManuals retrieves all manuals from the database, ordered by creation date descending
func GetAllManuals(db *sql.DB) ([]Manual, error) {
	rows, err := db.Query("SELECT id, name, filename, content_type, size, created_at, updated_at FROM manuals ORDER BY created_at DESC")
	if err != nil {
		return nil, err
	}
	// Read-only cursor over a plain SELECT: once the scan is done a close error changes nothing.
	defer func() { _ = rows.Close() }()

	var manuals []Manual
	for rows.Next() {
		var m Manual
		err := rows.Scan(&m.ID, &m.Name, &m.Filename, &m.ContentType, &m.Size, &m.CreatedAt, &m.UpdatedAt)
		if err != nil {
			return nil, err
		}
		manuals = append(manuals, m)
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	return manuals, nil
}

// GetManual retrieves a single manual by ID
func GetManual(db *sql.DB, id int) (*Manual, error) {
	var m Manual
	err := db.QueryRow("SELECT id, name, filename, content_type, size, created_at, updated_at FROM manuals WHERE id = ?", id).
		Scan(&m.ID, &m.Name, &m.Filename, &m.ContentType, &m.Size, &m.CreatedAt, &m.UpdatedAt)
	if err != nil {
		return nil, err
	}
	return &m, nil
}

// CreateManual inserts a new manual record and returns its ID
func CreateManual(db *sql.DB, manual *Manual) (int, error) {
	result, err := db.Exec("INSERT INTO manuals (name, filename, content_type, size) VALUES (?, ?, ?, ?)",
		manual.Name, manual.Filename, manual.ContentType, manual.Size)
	if err != nil {
		return 0, err
	}
	id, err := result.LastInsertId()
	if err != nil {
		return 0, err
	}
	return int(id), nil
}

// UpdateManual updates an existing manual's metadata
func UpdateManual(db *sql.DB, manual *Manual) error {
	_, err := db.Exec("UPDATE manuals SET name = ?, filename = ?, content_type = ?, size = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?",
		manual.Name, manual.Filename, manual.ContentType, manual.Size, manual.ID)
	return err
}

// DeleteManual removes a manual record by ID
func DeleteManual(db *sql.DB, id int) error {
	_, err := db.Exec("DELETE FROM manuals WHERE id = ?", id)
	return err
}

// UpdateManualFilename updates only the filename for a manual (used after file upload)
func UpdateManualFilename(db *sql.DB, id int, filename string) error {
	result, err := db.Exec("UPDATE manuals SET filename = ?, updated_at = CURRENT_TIMESTAMP WHERE id = ?", filename, id)
	if err != nil {
		return err
	}
	rows, err := result.RowsAffected()
	if err != nil {
		return fmt.Errorf("checking update result: %w", err)
	}
	if rows == 0 {
		// A zero-row UPDATE must not look like success: the record does not
		// exist, so any file already written for it would be orphaned.
		return fmt.Errorf("manual %d not found: %w", id, sql.ErrNoRows)
	}
	return nil
}
