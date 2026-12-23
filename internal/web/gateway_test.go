package web

import (
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"

	"apphub/internal/config"
	"apphub/internal/store"
)

func TestGatewayPrefixServesAppWithoutAuth(t *testing.T) {
	t.Setenv("TRIM_PKGVAR", "")
	dir := t.TempDir()
	cfg := config.Default()
	cfg.Storage.Path = filepath.Join(dir, "apphub.db")
	cfg.Storage.DownloadsDir = filepath.Join(dir, "downloads")
	cfg.Server.GatewayPrefix = "/app/tv-hub"
	st, err := store.Open(cfg.Storage.Path)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	staticFS, err := fs.Sub(staticEmbed, "static")
	if err != nil {
		t.Fatal(err)
	}
	logger := slog.New(slog.NewTextHandler(io.Discard, nil))
	s := &Server{cfg: &cfg, st: st, mux: http.NewServeMux(), static: staticFS, logger: logger}
	s.routes()
	h := s.Handler()

	req := httptest.NewRequest(http.MethodGet, "/app/tv-hub", nil)
	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if rec.Code != http.StatusSeeOther || rec.Header().Get("Location") != "/app/tv-hub/" {
		t.Fatalf("gateway root = %d Location=%q", rec.Code, rec.Header().Get("Location"))
	}

	for _, path := range []string{"/app/tv-hub/", "/app/tv-hub/api/devices", "/app/tv-hub/static/style.css"} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, req)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s status = %d: %s", path, rec.Code, rec.Body.String())
		}
	}

	req = httptest.NewRequest(http.MethodGet, "/app/tv-hub/", nil)
	rec = httptest.NewRecorder()
	h.ServeHTTP(rec, req)
	if !strings.Contains(rec.Body.String(), "static/app.js") {
		t.Fatalf("index page missing relative app.js: %s", rec.Body.String())
	}
}
