package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"regexp"
	"testing"
	"testing/fstest"
	"time"

	"github.com/bitofbytes-io/carma/internal/config"
)

func TestPublicIconAliases(t *testing.T) {
	t.Chdir("../..")
	srv, err := New(&config.Config{}, nil, nil, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	router := srv.Router()
	for _, name := range []string{"favicon.ico", "apple-touch-icon.png"} {
		t.Run(name, func(t *testing.T) {
			get := func(method, path, etag string) *httptest.ResponseRecorder {
				req := httptest.NewRequest(method, path, nil)
				if etag != "" {
					req.Header.Set("If-None-Match", etag)
				}
				resp := httptest.NewRecorder()
				router.ServeHTTP(resp, req)
				return resp
			}
			asset := get("GET", srv.static.URL(name), "")
			icon := get("GET", "/"+name, "")
			if asset.Code != http.StatusOK || icon.Code != http.StatusOK || icon.Body.Len() == 0 || !bytes.Equal(icon.Body.Bytes(), asset.Body.Bytes()) {
				t.Fatal("root icon did not serve the versioned asset")
			}
			etag := icon.Header().Get("ETag")
			if etag == "" || etag != asset.Header().Get("ETag") || icon.Header().Get("Cache-Control") != "no-cache" {
				t.Fatal("root icon did not inherit static cache headers")
			}
			if got := get("GET", "/"+name, etag); got.Code != http.StatusNotModified {
				t.Errorf("revalidation status = %d, want 304", got.Code)
			}
			if head := get("HEAD", "/"+name, ""); head.Code != http.StatusOK || head.Body.Len() != 0 {
				t.Errorf("HEAD returned %d with %d bytes", head.Code, head.Body.Len())
			}
		})
	}
}

func TestStaticAssetsVersionURLsAndRequireRevalidation(t *testing.T) {
	files := fstest.MapFS{"styles.css": {Data: []byte(".hero-actions>*{text-align:center}")}}
	static, err := newStaticAssets(files)
	if err != nil {
		t.Fatal(err)
	}
	link := static.URL("styles.css")
	if !regexp.MustCompile(`^/static/styles\.css\?v=[0-9a-f]{12}$`).MatchString(link) {
		t.Fatalf("styles.css URL = %q, want a content-hash version", link)
	}
	if got := static.URL("missing.css"); got != "/static/missing.css" {
		t.Fatalf("missing file URL = %q", got)
	}

	response := httptest.NewRecorder()
	static.ServeHTTP(response, httptest.NewRequest("GET", link, nil))
	if response.Code != http.StatusOK || response.Body.String() != ".hero-actions>*{text-align:center}" {
		t.Fatalf("GET %s = %d %q", link, response.Code, response.Body.String())
	}
	if got := response.Header().Get("Cache-Control"); got != "no-cache" {
		t.Fatalf("Cache-Control = %q, want no-cache", got)
	}
	etag := response.Header().Get("ETag")
	if etag != `"`+link[len("/static/styles.css?v="):]+`"` {
		t.Fatalf("ETag = %q, want the URL's version", etag)
	}

	revalidate := httptest.NewRequest("GET", "/static/styles.css", nil)
	revalidate.Header.Set("If-None-Match", etag)
	response = httptest.NewRecorder()
	static.ServeHTTP(response, revalidate)
	if response.Code != http.StatusNotModified {
		t.Fatalf("revalidation = %d, want 304", response.Code)
	}

	changed, err := newStaticAssets(fstest.MapFS{"styles.css": {Data: []byte(".hero-actions{gap:12px}")}})
	if err != nil {
		t.Fatal(err)
	}
	if changed.URL("styles.css") == link {
		t.Fatal("changed stylesheet kept the same URL")
	}
}

func TestStaticAssetsServeFilesEditedAfterStartup(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "styles.css")
	if err := os.WriteFile(path, []byte(".hero-actions>*{text-align:start}"), 0o644); err != nil {
		t.Fatal(err)
	}
	static, err := newStaticAssets(os.DirFS(dir))
	if err != nil {
		t.Fatal(err)
	}
	oldLink := static.URL("styles.css")
	response := httptest.NewRecorder()
	static.ServeHTTP(response, httptest.NewRequest("GET", oldLink, nil))
	oldETag := response.Header().Get("ETag")

	if err = os.WriteFile(path, []byte(".hero-actions>*{text-align:center}"), 0o644); err != nil {
		t.Fatal(err)
	}
	// Filesystems with coarse timestamps may not move the mtime of a
	// same-second edit, so move it explicitly.
	later := time.Now().Add(time.Minute)
	if err = os.Chtimes(path, later, later); err != nil {
		t.Fatal(err)
	}

	revalidate := httptest.NewRequest("GET", oldLink, nil)
	revalidate.Header.Set("If-None-Match", oldETag)
	response = httptest.NewRecorder()
	static.ServeHTTP(response, revalidate)
	if response.Code != http.StatusOK || response.Body.String() != ".hero-actions>*{text-align:center}" {
		t.Fatalf("revalidating an edited file = %d %q, want 200 with the new content", response.Code, response.Body.String())
	}
	newETag := response.Header().Get("ETag")
	if newETag == "" || newETag == oldETag {
		t.Fatalf("edited file ETag = %q, was %q", newETag, oldETag)
	}
	if newLink := static.URL("styles.css"); newLink == oldLink || newETag != `"`+newLink[len("/static/styles.css?v="):]+`"` {
		t.Fatalf("edited file URL = %q (was %q), ETag %q", newLink, oldLink, newETag)
	}
}

func TestStaticAssetsWithoutDirectoryLeaveURLsUnversioned(t *testing.T) {
	static, err := newStaticAssets(os.DirFS(filepath.Join(t.TempDir(), "missing")))
	if err != nil {
		t.Fatal(err)
	}
	if got := static.URL("styles.css"); got != "/static/styles.css" {
		t.Fatalf("URL = %q", got)
	}
}
