package server

import (
	"bytes"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
	"github.com/xuri/excelize/v2"
)

func TestXLSXDownloadFiltersAndGroupsServiceHistory(t *testing.T) {
	f := setup(t)
	outback := createVehicle(t, f)
	year := 2021
	now := f.s.now()
	tacoma := model.Vehicle{ID: uuid.New(), Nickname: "Tacoma", Year: &year, Make: "Toyota", Model: "Tacoma", CreatedAt: now, UpdatedAt: now}
	if _, err := f.store.CreateVehicle(t.Context(), tacoma, nil); err != nil {
		t.Fatal(err)
	}
	oil := serviceTypeNamed(t, f, "Oil change")
	tires := serviceTypeNamed(t, f, "Tire rotation")
	for _, record := range []model.Record{
		{ID: uuid.New(), VehicleID: outback.ID, ServiceTypeID: oil.ID, CreatedBy: f.user.ID, OccurredOn: time.Date(2025, 11, 14, 0, 0, 0, 0, time.UTC), CostCents: i64p(8900), Vendor: "Jiffy Lube", WarrantyUntilOn: new(time.Date(2028, 3, 3, 0, 0, 0, 0, time.UTC)), WarrantyUntilMiles: i64p(36000), CreatedAt: now, UpdatedAt: now},
		{ID: uuid.New(), VehicleID: outback.ID, ServiceTypeID: tires.ID, CreatedBy: f.user.ID, OccurredOn: time.Date(2026, 1, 20, 0, 0, 0, 0, time.UTC), CostCents: i64p(12000), Vendor: "Driveway", CreatedAt: now, UpdatedAt: now},
		{ID: uuid.New(), VehicleID: tacoma.ID, ServiceTypeID: tires.ID, CreatedBy: f.user.ID, OccurredOn: time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC), Vendor: "Tire Barn", CreatedAt: now, UpdatedAt: now},
	} {
		if _, err := f.store.CreateRecord(t.Context(), record, nil, f.s.today()); err != nil {
			t.Fatal(err)
		}
	}

	page := f.do(t, http.MethodGet, "/vehicles/"+outback.ID.String(), nil, "")
	if page.Code != http.StatusOK || !strings.Contains(page.Body.String(), `/export.csv?`) || !strings.Contains(page.Body.String(), `/export.xlsx?`) {
		t.Fatalf("vehicle page export links: %d", page.Code)
	}

	response := f.do(t, http.MethodGet, "/vehicles/"+outback.ID.String()+"/export.xlsx?direction=desc&sort=cost", nil, "")
	if response.Code != http.StatusOK {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	if got := response.Header().Get("Content-Type"); got != "application/vnd.openxmlformats-officedocument.spreadsheetml.sheet" {
		t.Fatalf("content type=%q", got)
	}
	if !strings.Contains(response.Header().Get("Content-Disposition"), "carma-dan-s-outback-2026-07-31.xlsx") {
		t.Fatalf("disposition=%q", response.Header().Get("Content-Disposition"))
	}
	book := openXLSX(t, response.Body.Bytes())
	if sheets := book.GetSheetList(); len(sheets) != 1 || sheets[0] != "Dan's Outback" {
		t.Fatalf("sheets=%v", sheets)
	}
	rows, err := book.GetRows("Dan's Outback")
	if err != nil || len(rows) != 4 {
		t.Fatalf("rows=%v err=%v", rows, err)
	}
	if len(rows[1]) < 7 || rows[1][5] != "2028-03-03" || rows[1][6] != "36,000" {
		t.Fatalf("saved warranty missing from %v", rows[1])
	}
	if rows[1][2] != "Oil change" || rows[2][2] != "Tire rotation" {
		t.Fatalf("order=%v", rows)
	}
	if total := rows[3]; len(total) < 5 || total[0] != "Total" || total[4] != "$209.00" {
		t.Fatalf("unfiltered total row=%v, want $209.00", total)
	}

	filtered := f.do(t, http.MethodGet, "/vehicles/"+outback.ID.String()+"/export.xlsx?q=Jiffy", nil, "")
	filteredBook := openXLSX(t, filtered.Body.Bytes())
	filteredRows, err := filteredBook.GetRows("Dan's Outback")
	if err != nil || len(filteredRows) != 3 || filteredRows[1][3] != "Jiffy Lube" {
		t.Fatalf("filtered=%v err=%v", filteredRows, err)
	}
	if total := filteredRows[2]; len(total) < 5 || total[0] != "Total" || total[4] != "$89.00" {
		t.Fatalf("filtered total row=%v, want $89.00", total)
	}

	global := f.do(t, http.MethodGet, "/records/export.xlsx", nil, "")
	if !strings.Contains(global.Header().Get("Content-Disposition"), "carma-all-records-2026-07-31.xlsx") {
		t.Fatalf("global disposition=%q", global.Header().Get("Content-Disposition"))
	}
	all := openXLSX(t, global.Body.Bytes())
	if sheets := all.GetSheetList(); len(sheets) != 2 || sheets[0] != "Dan's Outback" || sheets[1] != "Tacoma" {
		t.Fatalf("global sheets=%v", sheets)
	}
	tacomaRows, err := all.GetRows("Tacoma")
	if err != nil || len(tacomaRows) != 3 || tacomaRows[1][3] != "Tire Barn" {
		t.Fatalf("Tacoma rows=%v err=%v", tacomaRows, err)
	}

	unauth := httptest.NewRecorder()
	f.router.ServeHTTP(unauth, httptest.NewRequest(http.MethodGet, "http://example.com/records/export.xlsx", nil))
	if unauth.Code != http.StatusSeeOther {
		t.Fatalf("unauthenticated status=%d", unauth.Code)
	}
}

func openXLSX(t *testing.T, body []byte) *excelize.File {
	t.Helper()
	book, err := excelize.OpenReader(bytes.NewReader(body))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = book.Close() })
	return book
}
