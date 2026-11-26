package main

import (
	"compress/gzip"
	"database/sql"
	"fmt"
	"io"
	"mime/multipart"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/gosimple/slug"
)

// uploadFilePath resolves a stored filename to a path under uploads/. It
// rejects stored filenames that would escape the uploads directory (defense
// against poisoned DB rows): anything that is not a local path — absolute
// paths, "..", path separators — makes it return ok == false and the caller
// must not touch the filesystem.
func uploadFilePath(name string) (string, bool) {
	if !filepath.IsLocal(name) {
		return "", false
	}
	return filepath.Join("uploads", name), true
}

// saveManualFile handles gzip compression and file storage. On success it
// returns the stored filename. Once the output file has been created, every
// later failure removes it again, so a failed save never leaves a partial or
// orphaned file behind.
func saveManualFile(db *sql.DB, manualID int, fileHeader *multipart.FileHeader) (string, error) {
	file, err := fileHeader.Open()
	if err != nil {
		return "", fmt.Errorf("opening uploaded file: %w", err)
	}
	// Read-only handle on the upload: a close error here is not actionable.
	defer func() { _ = file.Close() }()

	ext := filepath.Ext(fileHeader.Filename)
	base := fileHeader.Filename[:len(fileHeader.Filename)-len(ext)]
	filename := strconv.Itoa(manualID) + "_" + time.Now().Format("20060102150405") + "_" + slug.Make(base) + ext + ".gz"

	path := filepath.Join("uploads", filename)
	out, err := os.Create(path)
	if err != nil {
		return "", fmt.Errorf("creating output file: %w", err)
	}

	// discardPartial closes the output file and deletes it. It is used on
	// every failure path after os.Create succeeded so nothing is left behind.
	discardPartial := func() {
		_ = out.Close() // failure path: the file is removed next, so a close error changes nothing
		_ = os.Remove(path)
	}

	gz := gzip.NewWriter(out)
	if _, err = io.Copy(gz, file); err != nil {
		_ = gz.Close() // best-effort flush before the partial output is discarded
		discardPartial()
		return "", fmt.Errorf("compressing file: %w", err)
	}
	if err := gz.Close(); err != nil {
		discardPartial()
		return "", fmt.Errorf("finalizing gzip: %w", err)
	}
	if err := out.Close(); err != nil {
		_ = os.Remove(path)
		return "", fmt.Errorf("closing output file: %w", err)
	}

	if err := UpdateManualFilename(db, manualID, filename); err != nil {
		// The DB row may not exist; never leave the file behind.
		_ = os.Remove(path)
		return "", fmt.Errorf("updating filename in DB: %w", err)
	}
	return filename, nil
}
