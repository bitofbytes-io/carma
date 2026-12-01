package ui

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/reminder"
	"github.com/google/uuid"
)

func TestDashboardOdometerFormSitsOutsideCardLink(t *testing.T) {
	r, err := New()
	if err != nil {
		t.Fatal(err)
	}
	miles := int64(62410)
	vehicle := model.Vehicle{ID: uuid.New(), Nickname: "Wagon", LatestOdometer: &miles}
	type data struct {
		Title, Error, Flash string
		Authenticated       bool
		User                *model.User
		NavVehicles         []model.Vehicle
		Vehicles            []model.Vehicle
		Attention           []reminder.Result
		Forecast            reminder.Forecast
		OdometerForm        OdometerForm

		RecallAlerts []RecallAlert
	}
	var b bytes.Buffer
	if err := r.Render(&b, "dashboard", data{Authenticated: true, User: &model.User{}, Vehicles: []model.Vehicle{vehicle}}); err != nil {
		t.Fatal(err)
	}
	body := b.String()
	card := body[strings.Index(body, `id="vehicle-card-`+vehicle.ID.String()+`"`):]
	link, form := strings.Index(card, `<a class="vehicle-link"`), strings.Index(card, `<form class="odometer-form"`)
	if link < 0 || form < 0 || !strings.Contains(card[link:form], "</a>") {
		t.Fatalf("mileage form is not after the card link: %s", card)
	}
	for _, want := range []string{"62410 mi", `name="return" value="dashboard"`, `aria-label="Current mileage for Wagon"`, `id="attention"`, `id="forecast"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("dashboard missing %s", want)
		}
	}

	b.Reset()
	update := data{OdometerForm: OdometerForm{Vehicle: vehicle, Return: "dashboard"}}
	if err := r.RenderNamed(&b, "dashboard", "odometer-update", update); err != nil {
		t.Fatal(err)
	}
	if body = b.String(); !strings.Contains(body, `id="vehicle-card-`+vehicle.ID.String()+`"`) || !strings.Contains(body, `<div hx-swap-oob="innerHTML:#attention">`) || !strings.Contains(body, `<div hx-swap-oob="innerHTML:#forecast">`) || strings.Contains(body, "<html") {
		t.Fatalf("odometer update partial: %s", body)
	}
}

func TestDashboardForecastSection(t *testing.T) {
	r, err := New()
	if err != nil {
		t.Fatal(err)
	}
	type data struct {
		Title, Error, Flash string
		Authenticated       bool
		User                *model.User
		NavVehicles         []model.Vehicle
		Vehicles            []model.Vehicle
		Attention           []reminder.Result
		Forecast            reminder.Forecast
		OdometerForm        OdometerForm
		RecallAlerts        []RecallAlert
	}
	render := func(t *testing.T, forecast reminder.Forecast) string {
		t.Helper()
		var b bytes.Buffer
		if err := r.RenderNamed(&b, "dashboard", "forecast-body", data{Forecast: forecast}); err != nil {
			t.Fatal(err)
		}
		return b.String()
	}

	t.Run("lists services with dates and costs", func(t *testing.T) {
		cost := int64(8950)
		vehicleID := uuid.New()
		forecast := reminder.Forecast{
			Items: 3, TotalCents: 8950, Unpriced: 2,
			Vehicles: []reminder.VehicleForecast{{
				VehicleID: vehicleID, VehicleName: "Wagon", TotalCents: 8950, Unpriced: 2,
				Items: []reminder.ForecastItem{
					{Reminder: model.Reminder{ServiceTypeName: "Wash"}, On: time.Date(2026, 8, 5, 0, 0, 0, 0, time.UTC), Overdue: true},
					{Reminder: model.Reminder{ServiceTypeName: "Oil change"}, On: time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC), CostCents: &cost},
					{Reminder: model.Reminder{ServiceTypeName: "Rotation"}, On: time.Date(2026, 10, 30, 0, 0, 0, 0, time.UTC)},
				},
			}},
		}
		body := render(t, forecast)
		for _, want := range []string{"Next 12 months", "≈ $89.50", `href="/vehicles/` + vehicleID.String() + `"`, "Wagon", "Oil change", "Sep 30, 2026", "Overdue", "No cost history", "2 services have no past cost to average"} {
			if !strings.Contains(body, want) {
				t.Fatalf("forecast missing %q: %s", want, body)
			}
		}
	})

	t.Run("zero-dollar costs are a real total", func(t *testing.T) {
		free := int64(0)
		forecast := reminder.Forecast{
			Items: 1,
			Vehicles: []reminder.VehicleForecast{{
				VehicleName: "Wagon",
				Items:       []reminder.ForecastItem{{Reminder: model.Reminder{ServiceTypeName: "Inspection"}, On: time.Date(2026, 9, 30, 0, 0, 0, 0, time.UTC), CostCents: &free}},
			}},
		}
		body := render(t, forecast)
		if strings.Count(body, "≈ $0.00") != 3 || strings.Contains(body, "No costs estimated") {
			t.Fatalf("zero total: %s", body)
		}
	})

	t.Run("totals say when they include services not listed", func(t *testing.T) {
		cost := int64(1000)
		item := reminder.ForecastItem{Reminder: model.Reminder{ServiceTypeName: "Wash"}, On: time.Date(2026, 8, 5, 0, 0, 0, 0, time.UTC), CostCents: &cost}
		for _, tc := range []struct {
			name     string
			unlisted int
			want     []string
		}{
			{name: "none left out", unlisted: 0},
			{name: "one left out", unlisted: 1, want: []string{"≈ $20.00 · includes 1 more not listed", "The totals also include 1 later repeat of frequent services that isn't listed."}},
			{name: "several left out", unlisted: 5, want: []string{"≈ $60.00 · includes 5 more not listed", "The totals also include 5 later repeats of frequent services that aren't listed."}},
		} {
			t.Run(tc.name, func(t *testing.T) {
				total := int64(1+tc.unlisted) * cost
				body := render(t, reminder.Forecast{
					Items: 1, TotalCents: total, Unlisted: tc.unlisted,
					Vehicles: []reminder.VehicleForecast{{VehicleName: "Wagon", TotalCents: total, Unlisted: tc.unlisted, Items: []reminder.ForecastItem{item}}},
				})
				for _, want := range tc.want {
					if !strings.Contains(body, want) {
						t.Fatalf("forecast missing %q: %s", want, body)
					}
				}
				if tc.unlisted == 0 && (strings.Contains(body, "not listed") || strings.Contains(body, "isn't listed")) {
					t.Fatalf("complete list says rows were left out: %s", body)
				}
			})
		}
	})

	t.Run("nothing expected", func(t *testing.T) {
		body := render(t, reminder.Forecast{})
		if !strings.Contains(body, "Nothing is expected in the next 12 months.") || strings.Contains(body, "forecast-total") || strings.Contains(body, "mileage history") {
			t.Fatalf("empty forecast: %s", body)
		}
	})

	t.Run("mileage history needed", func(t *testing.T) {
		body := render(t, reminder.Forecast{Undated: 1})
		if !strings.Contains(body, "1 mileage reminder needs more mileage history before it can be dated.") {
			t.Fatalf("undated note missing: %s", body)
		}
	})
}
