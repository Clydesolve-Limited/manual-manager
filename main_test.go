package main

import (
	"net/http"
	"net/http/httptest"
	"testing"

	"github.com/go-chi/chi/v5"
)

// TestRouteTable pins the HTTP surface registered by newRouter. The router
// under test is the REAL one — main() calls newRouter to build it — so this
// test guards the actual route table the server serves.
func TestRouteTable(t *testing.T) {
	_, router := newTestServer(t)
	mux, ok := router.(*chi.Mux)
	if !ok {
		t.Fatalf("router is %T, want *chi.Mux", router)
	}

	want := map[string]bool{
		"GET /":                     true,
		"ALL /images/*":             true, // Handle() registers every method
		"GET /manuals/new":          true,
		"POST /manuals":             true,
		"GET /manuals/{id}/edit":    true,
		"POST /manuals/{id}":        true,
		"POST /manuals/{id}/delete": true,
		"GET /manuals/{id}/view":    true,
		"GET /manuals/{id}/raw":     true,
		"GET /api/manuals/":         true,
		"POST /api/manuals/":        true,
		"GET /api/manuals/{id}/":    true,
		"PUT /api/manuals/{id}/":    true,
		"DELETE /api/manuals/{id}/": true,
	}

	got := map[string]bool{}
	err := chi.Walk(mux, func(method, route string, handler http.Handler, middleware ...func(http.Handler) http.Handler) error {
		if route == "/images/*" {
			// http.Handle registers the pattern for every method; collapse
			// the duplicates into a single entry.
			got["ALL /images/*"] = true
			return nil
		}
		got[method+" "+route] = true
		return nil
	})
	if err != nil {
		t.Fatalf("walk routes: %v", err)
	}

	for route := range want {
		if !got[route] {
			t.Errorf("route missing: %q", route)
		}
	}
	for route := range got {
		if !want[route] {
			t.Errorf("unexpected route: %q", route)
		}
	}
}

func TestUnknownRouteIs404(t *testing.T) {
	_, router := newTestServer(t)
	for _, path := range []string{"/nope", "/manuals/", "/api", "/api/manuals/1/bogus"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		router.ServeHTTP(rec, req)
		if rec.Code != http.StatusNotFound {
			t.Errorf("GET %s: status = %d, want 404", path, rec.Code)
		}
	}
}

func TestImagesStaticRoute(t *testing.T) {
	_, router := newTestServer(t)

	// The static handler maps /images/* onto ./templates, i.e. files are
	// served from ./templates/images/. The directory is empty in this repo.
	req := httptest.NewRequest(http.MethodGet, "/images/does-not-exist.png", nil)
	rec := httptest.NewRecorder()
	router.ServeHTTP(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}
