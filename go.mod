module manual-manager

go 1.26.0

// The release toolchain: go1.26.0's standard library carries reachable
// vulnerabilities (net/http, crypto/x509) that fail `make vulncheck`;
// go1.26.11 fixes them (verified: govulncheck reports 0). GOTOOLCHAIN=auto
// switches local builds here automatically; CI pins the same value.
toolchain go1.26.11

require (
	github.com/go-chi/chi/v5 v5.5.0
	github.com/gosimple/slug v1.15.0
	modernc.org/sqlite v1.63.0
)

require (
	github.com/dustin/go-humanize v1.1.0 // indirect
	github.com/google/uuid v1.6.0 // indirect
	github.com/gosimple/unidecode v1.0.1 // indirect
	github.com/mattn/go-isatty v0.0.24 // indirect
	github.com/ncruces/go-strftime v1.1.0 // indirect
	github.com/remyoudompheng/bigfft v0.0.0-20230129092748-24d4a6f8daec // indirect
	golang.org/x/sys v0.49.0 // indirect
	modernc.org/libc v1.80.1 // indirect
	modernc.org/mathutil v1.7.1 // indirect
	modernc.org/memory v1.12.1 // indirect
)
