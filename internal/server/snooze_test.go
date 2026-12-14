package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
)

func TestSnoozeHidesOverdueReminderUntilMatchingRecord(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	oil := serviceTypeNamed(t, f, "Oil change")
	tires := serviceTypeNamed(t, f, "Tire rotation")
	created := time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC)
	rm := f.saveReminder(t, v, oil, model.Reminder{IntervalMonths: new(1), CreatedAt: created})
	if body := f.do(t, http.MethodGet, "/", nil, "").Body.String(); !strings.Contains(body, "OVERDUE") || !strings.Contains(body, oil.Name) {
		t.Fatalf("dashboard missing overdue reminder: %s", body)
	}
	page := f.do(t, http.MethodGet, "/vehicles/"+v.ID.String()+"/reminders", nil, "").Body.String()
	for _, want := range []string{`class="status overdue"`, `aria-label="Snooze Oil change reminder"`, `value="2w"`, `value="1m"`, `value="500mi"`, `value="custom"`} {
		if !strings.Contains(page, want) {
			t.Fatalf("reminders page missing %q", want)
		}
	}

	f.postRedirect(t, "/vehicles/"+v.ID.String()+"/reminders/"+rm.ID.String()+"/snooze", url.Values{"preset": {"2w"}})
	page = f.do(t, http.MethodGet, "/vehicles/"+v.ID.String()+"/reminders", nil, "").Body.String()
	if !strings.Contains(page, "snoozed until Aug 14, 2026") || !strings.Contains(page, `class="status snoozed"`) || !strings.Contains(page, "Clear snooze") {
		t.Fatalf("snoozed reminder: %s", page)
	}
	vehiclePage := f.do(t, http.MethodGet, "/vehicles/"+v.ID.String(), nil, "").Body.String()
	if !strings.Contains(vehiclePage, "snoozed until Aug 14, 2026") || strings.Contains(vehiclePage, `class="status overdue"`) {
		t.Fatalf("vehicle page: %s", vehiclePage)
	}
	if body := f.do(t, http.MethodGet, "/", nil, "").Body.String(); strings.Contains(body, "OVERDUE") || !strings.Contains(body, "Nothing needs attention right now") {
		t.Fatalf("snoozed reminder stayed on the dashboard: %s", body)
	}

	update := url.Values{"service_type_id": {oil.ID.String()}, "months": {"2"}, "enabled": {"true"}}
	updateW := f.postForm(t, "/vehicles/"+v.ID.String()+"/reminders", update, true)
	rows, err := f.store.ListRemindersAsOf(t.Context(), &v.ID, true, f.s.today())
	if err != nil || updateW.Code != http.StatusOK || len(rows) != 1 || rows[0].IntervalMonths == nil || *rows[0].IntervalMonths != 2 || rows[0].SnoozedUntilOn == nil || rows[0].SnoozedUntilOn.Format(time.DateOnly) != "2026-08-14" {
		t.Fatalf("saving the interval cleared the snooze: code=%d rows=%+v err=%v body=%s", updateW.Code, rows, err, updateW.Body.String())
	}

	f.recordOn(t, v, tires, created, nil, nil)
	rows, _ = f.store.ListRemindersAsOf(t.Context(), &v.ID, true, f.s.today())
	if len(rows) != 1 || rows[0].SnoozedUntilOn == nil {
		t.Fatalf("unrelated record cleared the snooze: %+v", rows)
	}

	f.recordOn(t, v, oil, created, nil, nil)
	rows, _ = f.store.ListRemindersAsOf(t.Context(), &v.ID, true, f.s.today())
	if len(rows) != 1 || rows[0].SnoozedUntilOn != nil || rows[0].SnoozedUntilMiles != nil {
		t.Fatalf("matching record left the snooze in place: %+v", rows)
	}
	if body := f.do(t, http.MethodGet, "/", nil, "").Body.String(); !strings.Contains(body, "OVERDUE") {
		t.Fatalf("cleared snooze did not return the overdue reminder: %s", body)
	}
}

func TestSnoozePresetsCustomAndValidation(t *testing.T) {
	f := setup(t)
	v := createVehicleWithOdometer(t, f, "Ranger", "10000")
	oil := serviceTypeNamed(t, f, "Oil change")
	rm := f.saveReminder(t, v, oil, model.Reminder{IntervalMiles: i64p(1000), StartingOdometer: i64p(1000)})
	snoozeURL := "/vehicles/" + v.ID.String() + "/reminders/" + rm.ID.String() + "/snooze"
	missing := f.postForm(t, snoozeURL, url.Values{"preset": {"nope"}}, false)
	if missing.Code != http.StatusBadRequest || !strings.Contains(missing.Body.String(), "Choose a snooze option.") {
		t.Fatalf("unknown preset: %d %s", missing.Code, missing.Body.String())
	}
	empty := f.postForm(t, snoozeURL, url.Values{"preset": {"custom"}}, true)
	if empty.Code != http.StatusOK || strings.Contains(empty.Body.String(), "<html") || !strings.Contains(empty.Body.String(), "Choose a date or a mileage.") || !strings.Contains(empty.Body.String(), `id="snooze-`+rm.ID.String()+`" aria-controls="snooze-panel-`+rm.ID.String()+`" checked`) {
		t.Fatalf("empty custom snooze: %d %s", empty.Code, empty.Body.String())
	}
	low := f.postForm(t, snoozeURL, url.Values{"preset": {"custom"}, "until_miles": {"10000"}}, false)
	if low.Code != http.StatusBadRequest || !strings.Contains(low.Body.String(), "Snooze mileage must be above the current reading.") {
		t.Fatalf("low mileage: %d %s", low.Code, low.Body.String())
	}
	past := f.postForm(t, snoozeURL, url.Values{"preset": {"custom"}, "until_on": {"2026-07-31"}}, false)
	if past.Code != http.StatusBadRequest || !strings.Contains(past.Body.String(), "Choose a snooze date after today.") {
		t.Fatalf("past date: %d %s", past.Code, past.Body.String())
	}

	f.postRedirect(t, snoozeURL, url.Values{"preset": {"500mi"}})
	page := f.do(t, http.MethodGet, "/vehicles/"+v.ID.String()+"/reminders", nil, "").Body.String()
	if !strings.Contains(page, "snoozed until 10,500 mi") {
		t.Fatalf("+500 result: %s", page)
	}
	if body := f.do(t, http.MethodGet, "/", nil, "").Body.String(); strings.Contains(body, "OVERDUE") {
		t.Fatalf("mileage snooze stayed overdue: %s", body)
	}

	f.postRedirect(t, snoozeURL, url.Values{"preset": {"custom"}, "until_on": {"2026-11-13"}, "until_miles": {"15500"}})
	rows, _ := f.store.ListRemindersAsOf(t.Context(), &v.ID, true, f.s.today())
	if len(rows) != 1 || rows[0].SnoozedUntilOn == nil || rows[0].SnoozedUntilOn.Format(time.DateOnly) != "2026-11-13" || rows[0].SnoozedUntilMiles == nil || *rows[0].SnoozedUntilMiles != 15500 {
		t.Fatalf("custom snooze stored %+v", rows)
	}
	page = f.do(t, http.MethodGet, "/vehicles/"+v.ID.String()+"/reminders", nil, "").Body.String()
	if !strings.Contains(page, "snoozed until Nov 13, 2026 and 15,500 mi") {
		t.Fatalf("custom detail: %s", page)
	}

	cleared := f.postForm(t, snoozeURL, url.Values{"preset": {"clear"}}, true)
	if cleared.Code != http.StatusOK || strings.Contains(cleared.Body.String(), "snoozed until") {
		t.Fatalf("clear: %d %s", cleared.Code, cleared.Body.String())
	}
	rows, _ = f.store.ListRemindersAsOf(t.Context(), &v.ID, true, f.s.today())
	if len(rows) != 1 || rows[0].SnoozedUntilOn != nil || rows[0].SnoozedUntilMiles != nil {
		t.Fatalf("clear left %+v", rows)
	}
	if response := f.postForm(t, "/vehicles/"+v.ID.String()+"/reminders/"+uuid.NewString()+"/snooze", url.Values{"preset": {"2w"}}, false); response.Code != http.StatusNotFound {
		t.Fatalf("unknown reminder: %d", response.Code)
	}
}
