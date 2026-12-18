package server

import (
	"bytes"
	"context"
	"errors"
	"io"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/assets"
	"github.com/bitofbytes-io/carma/internal/auth"
	"github.com/bitofbytes-io/carma/internal/config"
	"github.com/bitofbytes-io/carma/internal/middleware"
	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/repository"
	"github.com/bitofbytes-io/carma/internal/testdb"
	"github.com/google/uuid"
)

type fixture struct {
	s      *Server
	router http.Handler
	store  *repository.Postgres
	cookie *http.Cookie
	user   model.User
}

type trackingAssetStore struct {
	assets.Store
	savedKeys  []string
	deletedKey string
}

func (s *trackingAssetStore) Save(ctx context.Context, source io.Reader, max int64) (assets.Object, error) {
	object, err := s.Store.Save(ctx, source, max)
	if err == nil {
		s.savedKeys = append(s.savedKeys, object.Key)
	}
	return object, err
}

func (s *trackingAssetStore) Delete(ctx context.Context, key string) error {
	s.deletedKey = key
	return s.Store.Delete(ctx, key)
}

func (s *trackingAssetStore) assertNoUpload(t *testing.T) {
	t.Helper()
	if len(s.savedKeys) != 0 || s.deletedKey != "" {
		t.Fatalf("saved=%v deleted=%s", s.savedKeys, s.deletedKey)
	}
}

func (s *trackingAssetStore) assertSingleUploadDeleted(t *testing.T) {
	t.Helper()
	if len(s.savedKeys) != 1 || s.deletedKey == "" || s.deletedKey != s.savedKeys[0] {
		t.Fatalf("saved=%q deleted=%q", s.savedKeys, s.deletedKey)
	}
	assertUploadMissing(t, s, s.deletedKey)
}

func assertUploadMissing(t *testing.T, store assets.Store, key string) {
	t.Helper()
	upload, err := store.Open(t.Context(), key)
	if upload != nil {
		_ = upload.Close()
	}
	if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("opening upload %q: got %v, want os.ErrNotExist", key, err)
	}
}

func assertUploadExists(t *testing.T, store assets.Store, key string) {
	t.Helper()
	upload, err := store.Open(t.Context(), key)
	if err != nil {
		t.Fatalf("upload %q missing: %v", key, err)
	}
	defer func() { _ = upload.Close() }()
	if _, err := io.ReadAll(upload); err != nil {
		t.Fatalf("reading upload %q: %v", key, err)
	}
}

type deleteSessionErrorStore struct {
	repository.Store
	err error
}

func (s deleteSessionErrorStore) DeleteSession(context.Context, uuid.UUID) error { return s.err }

func setup(t *testing.T) fixture {
	t.Helper()
	store := testdb.Store(t)
	a, e := assets.NewLocalStore(t.TempDir())
	if e != nil {
		t.Fatal(e)
	}
	cfg := &config.Config{AppEnv: "development", AuthMode: config.AuthDevelopment, SessionTTL: 90 * 24 * time.Hour, MaxUploadBytes: 25 << 20}
	svc := auth.NewService(store, cfg.SessionTTL, nil)
	u, token, e := svc.DevLogin(t.Context())
	if e != nil {
		t.Fatal(e)
	}
	srv, e := New(cfg, store, a, svc, nil)
	if e != nil {
		t.Fatal(e)
	}
	srv.now = func() time.Time { return time.Date(2026, 7, 31, 12, 0, 0, 0, time.UTC) }
	return fixture{srv, srv.Router(), store, &http.Cookie{Name: middleware.CookieName, Value: token}, u}
}

func (f fixture) do(t *testing.T, method, path string, body io.Reader, contentType string) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(method, "http://example.com"+path, body)
	if contentType != "" {
		r.Header.Set("Content-Type", contentType)
	}
	return f.serve(r)
}

func (f fixture) getOK(t *testing.T, path string) string {
	t.Helper()
	response := f.do(t, http.MethodGet, path, nil, "")
	if response.Code != http.StatusOK {
		t.Fatalf("GET %s returned %d: %s", path, response.Code, response.Body.String())
	}
	return response.Body.String()
}

func (f fixture) postForm(t *testing.T, path string, fields url.Values, htmx bool) *httptest.ResponseRecorder {
	t.Helper()
	r := httptest.NewRequest(http.MethodPost, "http://example.com"+path, strings.NewReader(fields.Encode()))
	r.Header.Set("Content-Type", "application/x-www-form-urlencoded")
	if htmx {
		r.Header.Set("HX-Request", "true")
	}
	return f.serve(r)
}

func (f fixture) postRedirect(t *testing.T, path string, fields url.Values) {
	t.Helper()
	if w := f.postForm(t, path, fields, false); w.Code != http.StatusSeeOther {
		t.Fatalf("POST %s: %d %s", path, w.Code, w.Body.String())
	}
}

func (f fixture) serve(r *http.Request) *httptest.ResponseRecorder {
	r.AddCookie(f.cookie)
	if r.Method != http.MethodGet {
		r.Header.Set("Origin", "http://example.com")
	}
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, r)
	return w
}

func formBody(t *testing.T, fields map[string]string, filename string, file []byte) (*bytes.Buffer, string) {
	return multipartFormBody(t, fields, "receipts", filename, file)
}

func multipartFormBody(t *testing.T, fields map[string]string, fileField, filename string, file []byte) (*bytes.Buffer, string) {
	t.Helper()
	var files []namedFile
	if filename != "" {
		files = []namedFile{{filename, file}}
	}
	return multipartFormBodyFiles(t, fields, fileField, files)
}

type namedFile struct {
	name string
	data []byte
}

func multipartFormBodyFiles(t *testing.T, fields map[string]string, fileField string, files []namedFile) (*bytes.Buffer, string) {
	t.Helper()
	var body bytes.Buffer
	writer := multipart.NewWriter(&body)
	for key, value := range fields {
		_ = writer.WriteField(key, value)
	}
	for _, file := range files {
		part, err := writer.CreateFormFile(fileField, file.name)
		if err != nil {
			t.Fatal(err)
		}
		_, _ = part.Write(file.data)
	}
	_ = writer.Close()
	return &body, writer.FormDataContentType()
}

func createVehicle(t *testing.T, f fixture) model.Vehicle {
	b, ct := formBody(t, map[string]string{"nickname": "Dan's Outback", "year": "2019", "make": "Subaru", "model": "Outback"}, "", nil)
	w := f.do(t, "POST", "/vehicles", b, ct)
	if w.Code != 303 {
		t.Fatalf("create vehicle: %d %s", w.Code, w.Body.String())
	}
	vs, e := f.store.ListVehicles(t.Context(), false, f.s.today())
	if e != nil || len(vs) != 1 {
		t.Fatalf("vehicles=%v err=%v", vs, e)
	}
	return vs[0]
}

func (f fixture) editMileage(t *testing.T, v model.Vehicle, miles string) {
	t.Helper()
	original := ""
	if v.LatestOdometer != nil {
		original = strconv.FormatInt(*v.LatestOdometer, 10)
	}
	body, contentType := formBody(t, map[string]string{"nickname": v.Nickname, "original_odometer": original, "current_odometer": miles}, "", nil)
	if w := f.do(t, http.MethodPost, "/vehicles/"+v.ID.String(), body, contentType); w.Code != http.StatusSeeOther {
		t.Fatalf("edit mileage: %d %s", w.Code, w.Body.String())
	}
}

func i64p(v int64) *int64 { return &v }

func (f fixture) recordOn(t *testing.T, v model.Vehicle, service model.ServiceType, on time.Time, miles, cents *int64) {
	t.Helper()
	now := f.s.now()
	_, err := f.store.CreateRecord(t.Context(), model.Record{
		ID: uuid.New(), VehicleID: v.ID, ServiceTypeID: service.ID, CreatedBy: f.user.ID,
		OccurredOn: on, OdometerMiles: miles, CostCents: cents, CreatedAt: now, UpdatedAt: now,
	}, nil, f.s.today())
	if err != nil {
		t.Fatal(err)
	}
}

func (f fixture) saveReminder(t *testing.T, v model.Vehicle, service model.ServiceType, r model.Reminder) model.Reminder {
	t.Helper()
	r.ID, r.VehicleID, r.ServiceTypeID = uuid.New(), v.ID, service.ID
	r.Enabled = true
	if r.CreatedAt.IsZero() {
		r.CreatedAt = f.s.now()
	}
	r.UpdatedAt = r.CreatedAt
	saved, err := f.store.UpsertReminder(t.Context(), r, f.s.today())
	if err != nil {
		t.Fatal(err)
	}
	return saved
}

func createAttachment(t *testing.T, f fixture) (model.Record, model.Attachment) {
	t.Helper()
	v := createVehicle(t, f)
	types, err := f.store.ListServiceTypes(t.Context())
	if err != nil || len(types) == 0 {
		t.Fatalf("service types=%v err=%v", types, err)
	}
	b, ct := formBody(t, map[string]string{
		"occurred_on":     "2026-07-30",
		"service_type_id": types[0].ID.String(),
		"odometer":        "62410",
		"cost":            "89.00",
		"vendor":          "Test Shop",
	}, "receipt.pdf", []byte("%PDF-1.7\nfixture"))
	response := f.do(t, http.MethodPost, "/vehicles/"+v.ID.String()+"/records", b, ct)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("create record: %d %s", response.Code, response.Body.String())
	}
	records, err := f.store.ListRecords(t.Context(), model.RecordQuery{VehicleID: &v.ID})
	if err != nil || len(records) != 1 {
		t.Fatalf("records=%v err=%v", records, err)
	}
	record, attachments, err := f.store.GetRecord(t.Context(), records[0].ID)
	if err != nil || len(attachments) != 1 {
		t.Fatalf("record=%v attachments=%v err=%v", record, attachments, err)
	}
	return record, attachments[0]
}

// assertHTMXConfirmedForm checks that the form posting to action is submitted by
// htmx, because htmx only shows hx-confirm prompts for requests it issues.
func assertHTMXConfirmedForm(t *testing.T, body, action, prompt string) {
	t.Helper()
	for _, tag := range regexp.MustCompile(`<form\b[^>]*>`).FindAllString(body, -1) {
		if !strings.Contains(tag, `action="`+action+`"`) {
			continue
		}
		if !strings.Contains(tag, `hx-post="`+action+`"`) || !strings.Contains(tag, `hx-confirm="`+prompt+`"`) {
			t.Fatalf("form %s is not an htmx-confirmed post", tag)
		}
		return
	}
	t.Fatalf("no form posts to %s", action)
}
