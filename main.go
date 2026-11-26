package main

import (
	"context"
	"database/sql"
	"flag"
	"fmt"
	"html/template"
	"log"
	"net/http"
	"net/url"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/go-chi/chi/v5"
	"github.com/go-chi/chi/v5/middleware"
)

// server holds the dependencies shared by every HTTP handler. main constructs
// a single server and registers its methods on the router; handlers read the
// database and templates from the receiver instead of package-level vars.
type server struct {
	db        *sql.DB
	templates *template.Template
}

// maxRequestBodyBytes caps the total size of an upload request body:
// a 50MB file plus ~1MB of multipart framing overhead. Requests larger
// than this are rejected with 413 before any record is created.
var maxRequestBodyBytes int64 = 51 << 20

// maxNameLen is the maximum accepted length (in bytes) of a manual's name.
const maxNameLen = 500

// version is the build version reported by -version. Release builds stamp it
// at link time with -ldflags "-X main.version=<value>"; a build without that
// stamp reports "dev". It must stay a var, not a const: the -X linker flag
// only sets string vars, and there is deliberately no second version literal
// to bump anywhere else.
var version = "dev"

// versionLine is the exact text -version prints to stdout.
func versionLine() string {
	return "manual-manager " + version
}

// securityHeaders sets hardening headers on every response before delegating
// to the next handler: MIME-sniffing is disabled, cross-origin requests carry
// only the bare origin as referrer (never path or query), and
// framing/embedding is restricted to the app itself.
func securityHeaders(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		w.Header().Set("X-Content-Type-Options", "nosniff")
		// NEVER "harden" this back to no-referrer: per the Referrer Policy
		// spec, no-referrer makes browsers serialize the origin as "null" on
		// non-GET/HEAD requests, so every legitimate same-origin form POST
		// arrives with Origin: null and sameOrigin below rejects it with a
		// false 403 (this was the production POST /manuals 403). sameOrigin
		// must not be loosened instead, because an attacker's sandboxed
		// iframe also sends Origin: null. strict-origin-when-cross-origin is
		// the modern browser default: it never leaks path or query
		// cross-origin, sends only the bare origin cross-origin (which the
		// client already reveals by connecting), and keeps Origin truthful
		// so sameOrigin works.
		w.Header().Set("Referrer-Policy", "strict-origin-when-cross-origin")
		w.Header().Set("Content-Security-Policy", "frame-ancestors 'self'; object-src 'none'")
		next.ServeHTTP(w, r)
	})
}

// sameOrigin is a lightweight CSRF mitigation for state-changing requests.
// Browsers attach Origin to cross-site POST/PUT/DELETE, so rejecting requests
// whose Origin host does not match the request host blocks cross-site form
// posts. Requests without an Origin header (curl and other API clients) pass
// through unchanged; malformed Origins are rejected.
func sameOrigin(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		switch r.Method {
		case http.MethodPost, http.MethodPut, http.MethodDelete:
		default:
			// Safe methods never trigger state changes; always allow.
			next.ServeHTTP(w, r)
			return
		}

		origin := r.Header.Get("Origin")
		if origin == "" {
			// No Origin (non-browser client) — allow.
			next.ServeHTTP(w, r)
			return
		}

		u, err := url.Parse(origin)
		if err != nil || u.Host == "" || !strings.EqualFold(u.Host, r.Host) {
			// One greppable line before the 403: without it the only trace of
			// a rejected upload was chi's access line and a bare 10-byte body.
			log.Printf("csrf: rejected %s %s: origin=%q host=%q remote=%q",
				r.Method, r.URL.Path, origin, r.Host, r.RemoteAddr)
			http.Error(w, "Forbidden", http.StatusForbidden)
			return
		}
		next.ServeHTTP(w, r)
	})
}

func main() {
	dbPath := flag.String("db", "manuals.db", "Path to SQLite database file")
	port := flag.String("port", "8080", "Server port")
	addr := flag.String("addr", "127.0.0.1", "Listen address (use 0.0.0.0 to accept connections from other hosts)")
	showVersion := flag.Bool("version", false, "Print the build version and exit")
	flag.Parse()

	// Report the version and exit before any startup side effects: no
	// template parse, no database, no listener.
	if *showVersion {
		fmt.Println(versionLine())
		return
	}

	log.Println("Starting Manual Manager...")

	if envPort := os.Getenv("PORT"); envPort != "" {
		*port = envPort
	}

	// Parse templates before opening the database so a missing templates/
	// directory fails fast, as it did when this ran at package init.
	tmpl := template.Must(template.ParseGlob("templates/*.html"))

	db, err := InitDB(*dbPath)
	if err != nil {
		log.Fatalf("Failed to initialize database: %v", err)
	}
	defer func() { _ = db.Close() }() // shutdown-only cleanup; the process exits next, so a close error changes nothing
	log.Println("Database initialized")

	if err := os.MkdirAll("uploads", 0755); err != nil {
		log.Fatalf("Failed to create uploads directory: %v", err)
	}

	s := &server{db: db, templates: tmpl}

	router := newRouter(s)

	httpServer := &http.Server{
		Addr:         *addr + ":" + *port,
		Handler:      router,
		ReadTimeout:  10 * time.Second,
		WriteTimeout: 10 * time.Second,
	}

	go func() {
		log.Printf("Server starting on http://%s:%s", *addr, *port)
		if err := httpServer.ListenAndServe(); err != nil && err != http.ErrServerClosed {
			log.Fatalf("Server error: %v", err)
		}
	}()

	quit := make(chan os.Signal, 1)
	signal.Notify(quit, syscall.SIGINT, syscall.SIGTERM)
	<-quit

	log.Println("Shutting down server...")
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()

	if err := httpServer.Shutdown(ctx); err != nil {
		log.Fatalf("Server forced to shutdown: %v", err)
	}
	log.Println("Server exited")
}

// newRouter builds the application's HTTP router: middleware (logger,
// timeout, security headers, same-origin check) followed by the full route
// table. It is shared by main() and the tests, so both exercise the same
// routes.
func newRouter(s *server) http.Handler {
	router := chi.NewRouter()
	router.Use(middleware.Logger)
	router.Use(middleware.Timeout(60 * time.Second))
	router.Use(securityHeaders)
	router.Use(sameOrigin)

	// Static images
	router.Handle("/images/*", http.FileServer(http.Dir("./templates")))

	// Web routes
	router.Get("/", s.HomeHandler)
	router.Get("/manuals/new", s.NewManualFormHandler)
	router.Post("/manuals", s.CreateManualHandler)
	router.Get("/manuals/{id}/edit", s.EditManualFormHandler)
	router.Post("/manuals/{id}", s.UpdateManualHandler)
	router.Post("/manuals/{id}/delete", s.DeleteManualHandler)
	router.Get("/manuals/{id}/view", s.ServeManualHandler)
	router.Get("/manuals/{id}/raw", s.DownloadManualHandler)

	// API routes
	router.Route("/api/manuals", func(r chi.Router) {
		r.Get("/", s.APIListManuals)
		r.Post("/", s.APICreateManual)
		r.Route("/{id}", func(r chi.Router) {
			r.Get("/", s.APIGetManual)
			r.Put("/", s.APIUpdateManual)
			r.Delete("/", s.APIDeleteManual)
		})
	})

	return router
}
