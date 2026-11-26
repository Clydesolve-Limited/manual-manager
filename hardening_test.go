package main

// Hardening tests added with the 2026-11-25 security change set: request
// size cap, name length cap, Origin/CSRF enforcement, security headers,
// and the uploads/ path-traversal guard on stored filenames.

import (
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
)

func TestUploadSizeCap(t *testing.T) {
	// Shrink the cap for this test and restore it afterwards. Tests in this
	// package run sequentially (no t.Parallel), so mutating the var is safe.
	old := maxRequestBodyBytes
	maxRequestBodyBytes = 1 << 20
	t.Cleanup(func() { maxRequestBodyBytes = old })

	big := make([]byte, 2<<20) // 2MB, twice the test cap

	t.Run("web create returns 413", func(t *testing.T) {
		s, router := newTestServer(t)
		req := multipartRequest(t, http.MethodPost, "/manuals",
			map[string]string{"name": "Too Big"},
			uploadFile{field: "manual_file", name: "big.pdf", data: big},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want 413; body = %s", rec.Code, rec.Body.String())
		}
		assertNoManuals(t, s)
	})

	t.Run("api create returns 413 JSON", func(t *testing.T) {
		s, router := newTestServer(t)
		req := multipartRequest(t, http.MethodPost, "/api/manuals/",
			map[string]string{"name": "Too Big"},
			uploadFile{field: "manual_file", name: "big.pdf", data: big},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want 413; body = %s", rec.Code, rec.Body.String())
		}
		decodeError(t, rec, "Request body too large")
		assertNoManuals(t, s)
	})
}

func TestNameTooLong(t *testing.T) {
	longName := strings.Repeat("a", maxNameLen+1)

	t.Run("web create re-renders form", func(t *testing.T) {
		s, router := newTestServer(t)
		req := multipartRequest(t, http.MethodPost, "/manuals",
			map[string]string{"name": longName},
			uploadFile{field: "manual_file", name: "ok.pdf", data: []byte("%PDF")},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200 (form re-render); body = %s", rec.Code, rec.Body.String())
		}
		if !strings.Contains(rec.Body.String(), "Name is too long") {
			t.Error("validation message missing")
		}
		assertNoManuals(t, s)
		if files := listUploads(t); len(files) != 0 {
			t.Errorf("uploads not empty: %v", files)
		}
	})

	t.Run("api create returns 400", func(t *testing.T) {
		s, router := newTestServer(t)
		req := multipartRequest(t, http.MethodPost, "/api/manuals/",
			map[string]string{"name": longName},
			uploadFile{field: "manual_file", name: "ok.pdf", data: []byte("%PDF")},
		)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
		}
		decodeError(t, rec, "Name is too long")
		assertNoManuals(t, s)
	})
}

func TestSameOriginEnforcement(t *testing.T) {
	s, router := newTestServer(t)
	victim := seedManual(t, s.db, Manual{Name: "Victim", ContentType: "application/pdf", Size: 1})

	// Cross-site Origin on a state-changing request → 403, nothing deleted.
	req := multipartRequest(t, http.MethodPost, "/manuals/"+itoa(victim.ID)+"/delete", nil)
	req.Header.Set("Origin", "https://evil.example")
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusForbidden {
		t.Fatalf("cross-origin status = %d, want 403", rec.Code)
	}
	if _, err := GetManual(s.db, victim.ID); err != nil {
		t.Fatalf("record must survive cross-origin delete: %v", err)
	}

	// Same-origin (httptest's default Host is example.com) → allowed.
	req2 := multipartRequest(t, http.MethodPost, "/manuals/"+itoa(victim.ID)+"/delete", nil)
	req2.Header.Set("Origin", "http://example.com")
	rec2 := httptest.NewRecorder()
	router.ServeHTTP(rec2, req2)

	if rec2.Code != http.StatusSeeOther {
		t.Fatalf("same-origin status = %d, want 303; body = %s", rec2.Code, rec2.Body.String())
	}
	if _, err := GetManual(s.db, victim.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("record not deleted on same-origin request: %v", err)
	}

	// No Origin header at all (curl / API clients) → allowed.
	other := seedManual(t, s.db, Manual{Name: "No Origin", ContentType: "application/pdf", Size: 1})
	req3 := multipartRequest(t, http.MethodPost, "/manuals/"+itoa(other.ID)+"/delete", nil)
	rec3 := httptest.NewRecorder()
	router.ServeHTTP(rec3, req3)

	if rec3.Code != http.StatusSeeOther {
		t.Fatalf("no-origin status = %d, want 303; body = %s", rec3.Code, rec3.Body.String())
	}
	if _, err := GetManual(s.db, other.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Fatalf("record not deleted without Origin: %v", err)
	}
}

func TestSecurityHeaders(t *testing.T) {
	s, router := newTestServer(t)

	req := httptest.NewRequest(http.MethodGet, "/", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
	if got := rec.Header().Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}
	// no-referrer must never come back here: per the Referrer Policy spec it
	// makes browsers serialize the origin as "null" on POST/PUT/DELETE, so
	// sameOrigin would 403 every legitimate form upload (the production
	// POST /manuals 403). See the comment on the Set call in securityHeaders.
	if got := rec.Header().Get("Referrer-Policy"); got != "strict-origin-when-cross-origin" {
		t.Errorf("Referrer-Policy = %q, want strict-origin-when-cross-origin", got)
	}
	if csp := rec.Header().Get("Content-Security-Policy"); !strings.Contains(csp, "frame-ancestors 'self'") {
		t.Errorf("CSP = %q, want frame-ancestors 'self'", csp)
	}

	// The inline view of an HTML manual replaces the global CSP with a
	// sandboxed one so uploaded scripts get an opaque origin.
	m := createViaWeb(t, s, router, "XSS Page", "xss.html", []byte("<html><script>alert(1)</script></html>"))
	viewReq := httptest.NewRequest(http.MethodGet, "/manuals/"+itoa(m.ID)+"/view", nil)
	viewRec := httptest.NewRecorder()
	router.ServeHTTP(viewRec, viewReq)

	if viewRec.Code != http.StatusOK {
		t.Fatalf("view status = %d, want 200", viewRec.Code)
	}
	csp := viewRec.Header().Get("Content-Security-Policy")
	if !strings.Contains(csp, "sandbox") {
		t.Errorf("HTML view CSP = %q, want sandbox", csp)
	}
	if !strings.Contains(csp, "frame-ancestors 'self'") {
		t.Errorf("HTML view CSP = %q, want frame-ancestors 'self'", csp)
	}

	// PDF preview keeps the global (non-sandboxed) CSP.
	pdf := createViaWeb(t, s, router, "Plain PDF", "plain.pdf", []byte("%PDF"))
	pdfReq := httptest.NewRequest(http.MethodGet, "/manuals/"+itoa(pdf.ID)+"/view", nil)
	pdfRec := httptest.NewRecorder()
	router.ServeHTTP(pdfRec, pdfReq)

	if pdfRec.Code != http.StatusOK {
		t.Fatalf("pdf view status = %d, want 200", pdfRec.Code)
	}
	if csp := pdfRec.Header().Get("Content-Security-Policy"); strings.Contains(csp, "sandbox") {
		t.Errorf("PDF view CSP = %q, want no sandbox", csp)
	}
}

// TestOriginNotNullingHeaders is a regression guard for the class of bug
// behind the production POST /manuals 403: a Referrer-Policy of no-referrer
// makes browsers serialize the origin as "null" on state-changing requests,
// so sameOrigin rejects legitimate same-origin form posts. It also asserts
// that non-view routes never carry a sandboxed CSP (the HTML view case is
// already covered by TestSecurityHeaders above).
func TestOriginNotNullingHeaders(t *testing.T) {
	_, router := newTestServer(t)

	for _, path := range []string{"/", "/manuals/new", "/api/manuals/"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)

		if got := rec.Header().Get("Referrer-Policy"); got == "no-referrer" {
			t.Errorf("%s: Referrer-Policy = %q, must not be no-referrer (nulls Origin on POST and breaks sameOrigin)", path, got)
		}
		if csp := rec.Header().Get("Content-Security-Policy"); strings.Contains(csp, "sandbox") {
			t.Errorf("%s: CSP = %q, must not sandbox non-view routes", path, csp)
		}
	}
}

func TestServingPathTraversalGuard(t *testing.T) {
	const sentinel = "traversal-sentinel.txt"
	if err := os.WriteFile(sentinel, []byte("sentinel"), 0o644); err != nil {
		t.Fatalf("write sentinel: %v", err)
	}
	t.Cleanup(func() { _ = os.Remove(sentinel) })

	s, router := newTestServer(t)
	// A poisoned DB row points outside uploads/.
	m := seedManual(t, s.db, Manual{Name: "Evil", Filename: "../" + sentinel, ContentType: "application/pdf", Size: 1})

	// View must 404 without opening the file.
	viewReq := httptest.NewRequest(http.MethodGet, "/manuals/"+itoa(m.ID)+"/view", nil)
	viewRec := httptest.NewRecorder()
	router.ServeHTTP(viewRec, viewReq)
	if viewRec.Code != http.StatusNotFound {
		t.Errorf("view status = %d, want 404", viewRec.Code)
	}

	// Download must 404 without opening the file.
	rawReq := httptest.NewRequest(http.MethodGet, "/manuals/"+itoa(m.ID)+"/raw", nil)
	rawRec := httptest.NewRecorder()
	router.ServeHTTP(rawRec, rawReq)
	if rawRec.Code != http.StatusNotFound {
		t.Errorf("raw status = %d, want 404", rawRec.Code)
	}

	// Delete skips the unsafe file removal but still deletes the record.
	delReq := multipartRequest(t, http.MethodPost, "/manuals/"+itoa(m.ID)+"/delete", nil)
	delRec := httptest.NewRecorder()
	router.ServeHTTP(delRec, delReq)
	if delRec.Code != http.StatusSeeOther {
		t.Fatalf("delete status = %d, want 303; body = %s", delRec.Code, delRec.Body.String())
	}
	if _, err := GetManual(s.db, m.ID); !errors.Is(err, sql.ErrNoRows) {
		t.Errorf("record not deleted: %v", err)
	}

	data, err := os.ReadFile(sentinel)
	if err != nil {
		t.Fatalf("sentinel file lost: %v", err)
	}
	if string(data) != "sentinel" {
		t.Errorf("sentinel content = %q, want %q", data, "sentinel")
	}
}
