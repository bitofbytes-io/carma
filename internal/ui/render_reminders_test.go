package ui

import (
	"strings"
	"testing"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/reminder"
	"github.com/google/uuid"
)

func TestRemindersTemplateUsesLabeledResponsiveStructure(t *testing.T) {
	r := newTestRenderer(t)
	vehicle := model.Vehicle{ID: uuid.New(), Nickname: "Ranger"}
	serviceType := model.ServiceType{ID: uuid.New(), Name: "Oil change"}
	reminderID := uuid.New()
	months := 6
	row := reminder.Result{
		Reminder: model.Reminder{
			ID: reminderID, VehicleID: vehicle.ID, ServiceTypeID: serviceType.ID,
			ServiceTypeName: serviceType.Name, IntervalMonths: &months, Enabled: true,
		},
		Status: reminder.OK,
	}
	body := r.renderPage(t, "reminders", PageData{
		Authenticated: true, User: &model.User{}, Vehicle: vehicle,
		Types: []model.ServiceType{serviceType}, Reminders: []reminder.Result{row},
	})
	header, _, _ := strings.Cut(body, `class="reminder-row reminder-entry"`)
	for _, want := range []string{
		`class="reminder-row header" aria-hidden="true"`, `class="reminder-header-fields"`,
		">Service type<", ">Every (months)<", ">Every (miles)<", ">Status<", ">Enabled<", ">Actions<",
	} {
		var found bool
		_, header, found = strings.Cut(header, want)
		if !found {
			t.Fatalf("missing or out-of-order reminder heading %q", want)
		}
	}
	for _, want := range []string{
		`class="reminder-row reminder-entry"`,
		`class="reminder-field reminder-enabled"`,
		`class="reminder-actions"`,
		`<form id="reminder-` + reminderID.String() + `"`,
		`form="reminder-` + reminderID.String() + `"`,
		`<span class="field-label">Service type</span>`,
		`<span class="field-label">Every (months)</span>`,
		`<span class="field-label">Every (miles)</span>`,
		`aria-label="Enable Oil change reminder"`,
		`aria-label="Snooze Oil change reminder"`,
		`name="preset" value="2w"`,
		`>2 weeks</button>`,
		`name="preset" value="1m"`,
		`>1 month</button>`,
		`name="preset" value="500mi"`,
		`>+500 mi</button>`,
		`name="preset" value="custom"`,
		`aria-label="Snooze Oil change until date"`,
		`aria-label="Snooze Oil change until mileage"`,
		`<label><span>Service type</span><select name="service_type_id"`,
	} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing responsive/accessibility structure %q in %s", want, body)
		}
	}
}
