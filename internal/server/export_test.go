package server

import (
	"encoding/csv"
	"errors"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/repository"
	"github.com/google/uuid"
)

func TestReceiptRangeAndAccess(t *testing.T) {
	f := setup(t)
	record, attachment := createAttachment(t, f)
	if record.AttachmentCount != 1 {
		t.Fatalf("attachment count=%d", record.AttachmentCount)
	}
	recordPath := "/records/" + record.ID.String()
	path := "/attachments/" + attachment.ID.String()
	detail := f.do(t, http.MethodGet, recordPath, nil, "")
	assertHTMXConfirmedForm(t, detail.Body.String(), recordPath+"/delete", "Delete this record and its receipts?")
	assertHTMXConfirmedForm(t, detail.Body.String(), path+"/delete", "Delete this receipt?")
	req := httptest.NewRequest(http.MethodGet, "http://example.com"+path, nil)
	req.Header.Set("Range", "bytes=0-4")
	rw := f.serve(req)
	if rw.Code != http.StatusPartialContent || rw.Body.String() != "%PDF-" {
		t.Fatalf("range: %d %q", rw.Code, rw.Body.String())
	}
	unauth := httptest.NewRecorder()
	f.router.ServeHTTP(unauth, httptest.NewRequest("GET", "http://example.com"+path, nil))
	if unauth.Code != http.StatusSeeOther || !strings.HasPrefix(unauth.Header().Get("Location"), "/login?redirect=") {
		t.Fatalf("attachment auth: %d %s", unauth.Code, unauth.Header().Get("Location"))
	}
	notFound := f.do(t, "GET", "/attachments/"+uuid.NewString(), nil, "")
	if notFound.Code != http.StatusNotFound {
		t.Fatalf("attachment not found: %d", notFound.Code)
	}
	deleted := f.postForm(t, path+"/delete", nil, false)
	if deleted.Code != http.StatusSeeOther || deleted.Header().Get("Location") != recordPath {
		t.Fatalf("delete status=%d location=%q", deleted.Code, deleted.Header().Get("Location"))
	}
	if _, err := f.store.GetAttachment(t.Context(), attachment.ID); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("attachment metadata remains: %v", err)
	}
	assertUploadMissing(t, f.s.assets, attachment.StorageKey)
}

func TestVehicleCSVFiltersBySearchAndService(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	oil := serviceTypeNamed(t, f, "Oil change")
	tires := serviceTypeNamed(t, f, "Tire rotation")
	path := "/vehicles/" + v.ID.String()
	// Each filter must exclude a row that matches the other.
	for _, row := range []struct {
		service model.ServiceType
		vendor  string
	}{{oil, "Jiffy Lube"}, {tires, "Jiffy Lube"}, {oil, "Other Shop"}} {
		b, ct := formBody(t, map[string]string{"occurred_on": "2026-07-30", "service_type_id": row.service.ID.String(), "vendor": row.vendor}, "", nil)
		if w := f.do(t, http.MethodPost, path+"/records", b, ct); w.Code != http.StatusSeeOther {
			t.Fatal(w.Code)
		}
	}
	w := f.do(t, http.MethodGet, path+"/export.csv?q=Jiffy&type="+oil.ID.String(), nil, "")
	if w.Code != http.StatusOK {
		t.Fatalf("CSV status=%d", w.Code)
	}
	rows, err := csv.NewReader(strings.NewReader(strings.TrimPrefix(w.Body.String(), "\ufeff"))).ReadAll()
	if err != nil || len(rows) != 2 || len(rows[1]) < 6 || rows[1][2] != oil.Name || rows[1][5] != "Jiffy Lube" {
		t.Fatalf("csv=%v err=%v", rows, err)
	}
}

func TestExportFilenameUsesHouseholdDate(t *testing.T) {
	f := setup(t)
	f.s.cfg.Location = time.FixedZone("EDT", -4*3600)
	f.s.now = func() time.Time { return time.Date(2026, 8, 1, 1, 0, 0, 0, time.UTC) }
	for _, ext := range []string{"csv", "xlsx"} {
		w := f.do(t, http.MethodGet, "/records/export."+ext, nil, "")
		if w.Code != http.StatusOK || !strings.Contains(w.Header().Get("Content-Disposition"), "2026-07-31") {
			t.Errorf("%s: %d %q", ext, w.Code, w.Header().Get("Content-Disposition"))
		}
	}
}
