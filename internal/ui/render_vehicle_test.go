package ui

import (
	"strings"
	"testing"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/reminder"
	"github.com/google/uuid"
)

func TestVehicleTemplateLinksAndRecordFilters(t *testing.T) {
	r := newTestRenderer(t)
	v := model.Vehicle{ID: uuid.New(), Nickname: "Outback"}
	vehicleURL := "/vehicles/" + v.ID.String()
	body := r.renderPage(t, "vehicle", PageData{
		Authenticated: true, User: &model.User{}, Vehicle: v, RecordsURL: vehicleURL,
		Types: []model.ServiceType{{ID: uuid.New(), Name: "Oil change"}},
	})
	for _, want := range []string{
		`href="` + vehicleURL + `/export.csv?"`,
		`href="` + vehicleURL + `/export.xlsx?"`,
		`href="` + vehicleURL + `/history/print"`,
		"Manage reminders",
	} {
		if !strings.Contains(body, want) {
			t.Errorf("vehicle page missing %q", want)
		}
	}
	for _, name := range []string{"Search records", "Filter by service type", "From date", "To date", "Sort records by", "Sort direction"} {
		if !strings.Contains(body, `aria-label="`+name+`"`) {
			t.Fatalf("missing accessible name %q", name)
		}
	}
}

func TestVehicleTemplateRendersReminderIntervals(t *testing.T) {
	r := newTestRenderer(t)
	months6 := 6
	months12 := 12
	var miles10000 int64 = 10000
	var miles30000 int64 = 30000
	tests := []struct {
		name   string
		months *int
		miles  *int64
		want   string
	}{
		{name: "months and mileage", months: &months6, miles: &miles10000, want: "6 mo / 10000 mi"},
		{name: "mileage only", miles: &miles30000, want: "30000 mi"},
		{name: "months only", months: &months12, want: "12 mo"},
		{name: "neither", want: ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			vehicle := model.Vehicle{ID: uuid.New(), Nickname: "Outback"}
			row := reminder.Result{
				Reminder: model.Reminder{
					ID:              uuid.New(),
					VehicleID:       vehicle.ID,
					ServiceTypeID:   uuid.New(),
					ServiceTypeName: "Oil change",
					IntervalMonths:  tt.months,
					IntervalMiles:   tt.miles,
					Enabled:         true,
				},
				Status: reminder.OK,
			}
			rendered := r.renderPage(t, "vehicle", PageData{
				Authenticated: true, User: &model.User{}, Vehicle: vehicle,
				Reminders: []reminder.Result{row},
			})
			if want := "<small>" + tt.want + "</small>"; !strings.Contains(rendered, want) {
				t.Fatalf("missing reminder interval %q in %s", want, rendered)
			}
		})
	}
}

func TestRecordFormEscapesVendorsAndUsesConfiguredLimit(t *testing.T) {
	r := newTestRenderer(t)
	data := PageData{Vendors: []string{`O'Reilly & "Sons"`}, MaxUploadBytes: 3 << 20}
	if form := r.renderPage(t, "record-form", data); !strings.Contains(form, `<option value="O&#39;Reilly &amp; &#34;Sons&#34;">`) || !strings.Contains(form, "3 MiB each") {
		t.Fatal("missing escaped vendor or configured upload limit")
	}
}
