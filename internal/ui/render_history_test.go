package ui

import (
	"strings"
	"testing"
	"time"

	carmaexport "github.com/bitofbytes-io/carma/internal/export"
	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
)

func TestHistoryPrintHidesCosts(t *testing.T) {
	r := newTestRenderer(t)
	oil, tires := int64(8900), int64(45050)
	records := []model.Record{
		{ServiceTypeName: "Oil change", CostCents: &oil},
		{ServiceTypeName: "Tire replacement", CostCents: &tires},
	}
	page := PageData{Records: records, History: carmaexport.Summarize(records), HideCosts: true}

	body := r.renderPage(t, "history-print", page)
	if !strings.Contains(body, "Oil change") || !strings.Contains(body, "Tire replacement") {
		t.Fatalf("hidden costs should keep service records:\n%s", body)
	}
	for _, absent := range []string{"Total spent", "$", "89.00", "450.50", "539.50", ">Cost</th>", `data-label="Cost"`} {
		if strings.Contains(body, absent) {
			t.Errorf("hidden costs still show %q:\n%s", absent, body)
		}
	}
}

func TestWarrantyBadgeAndHistoryColumn(t *testing.T) {
	r := newTestRenderer(t)
	until := time.Date(2028, 3, 3, 0, 0, 0, 0, time.UTC)
	limit := int64(36000)
	active := model.Record{ID: uuid.New(), OccurredOn: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), ServiceTypeName: "Battery", WarrantyUntilOn: &until, WarrantyUntilMiles: &limit}
	expired := model.Record{ID: uuid.New(), OccurredOn: time.Date(2024, 1, 2, 0, 0, 0, 0, time.UTC), ServiceTypeName: "Brakes", WarrantyUntilMiles: &limit}
	none := model.Record{ID: uuid.New(), OccurredOn: time.Date(2025, 1, 2, 0, 0, 0, 0, time.UTC), ServiceTypeName: "Wipers"}
	records := []model.Record{expired, none, active}
	vehicle := model.Vehicle{ID: uuid.New(), Nickname: "Outback"}
	page := PageData{
		Authenticated: true, User: &model.User{}, Vehicle: vehicle, RecordsURL: "/vehicles/" + vehicle.ID.String(),
		Records: records, History: carmaexport.Summarize(records),
		Generated: time.Date(2026, 7, 31, 0, 0, 0, 0, time.UTC), WarrantyActive: map[uuid.UUID]bool{active.ID: true},
	}

	body := r.renderPage(t, "vehicle", page)
	if got := strings.Count(body, "Under warranty until"); got != 1 || !strings.Contains(body, "Under warranty until Mar 3, 2028 or 36,000 mi") {
		t.Fatalf("vehicle list badges=%d: %s", got, body)
	}

	for _, template := range []string{"history-print", "history"} {
		html := r.renderPage(t, template, page)
		for _, want := range []string{">Warranty</th>", "Until Mar 3, 2028 or 36,000 mi", `<span class="muted">Active</span>`, "Until 36,000 mi", `<span class="muted">Expired</span>`} {
			if !strings.Contains(html, want) {
				t.Fatalf("%s missing %q:\n%s", template, want, html)
			}
		}
	}

	for _, tc := range []struct {
		name   string
		record model.Record
		active bool
		want   string
	}{
		{name: "active", record: active, active: true, want: "Under warranty until Mar 3, 2028 or 36,000 mi"},
		{name: "expired", record: expired, want: "Expired · was until 36,000 mi"},
		{name: "none", record: none},
	} {
		page.Record = tc.record
		page.WarrantyActive = map[uuid.UUID]bool{tc.record.ID: tc.active}
		html := r.renderPage(t, "record", page)
		if tc.want == "" {
			if strings.Contains(html, "<dt>Warranty</dt>") {
				t.Fatalf("%s: record without warranty shows a warranty row", tc.name)
			}
			continue
		}
		if !strings.Contains(html, tc.want) {
			t.Fatalf("%s missing %q:\n%s", tc.name, tc.want, html)
		}
		if got := strings.Contains(html, `class="warranty-badge"`); got != tc.active {
			t.Fatalf("%s badge present=%v want=%v", tc.name, got, tc.active)
		}
	}

	page.Record = model.Record{ID: uuid.New(), OccurredOn: until, WarrantyUntilOn: &until, WarrantyUntilMiles: &limit}
	body = r.renderPage(t, "record-form", page)
	for _, want := range []string{`name="warranty_until" value="2028-03-03"`, `name="warranty_miles" value="36000"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("record form missing %q:\n%s", want, body)
		}
	}
}
