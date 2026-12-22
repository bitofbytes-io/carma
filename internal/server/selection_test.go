package server

import (
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/bitofbytes-io/carma/internal/auth"
	"github.com/bitofbytes-io/carma/internal/middleware"
	"github.com/bitofbytes-io/carma/internal/model"
)

func TestHomeSelectionPerDriver(t *testing.T) {
	f := setup(t)
	if body := f.getOK(t, "/"); !strings.Contains(body, "No active vehicles") || !strings.Contains(body, `href="/vehicles/archived"`) {
		t.Fatal("missing add/restore entry point")
	}
	first := createVehicleWithOdometer(t, f, "Benz", "165")
	ranger := createVehicleWithOdometer(t, f, "Ranger", "1459")
	id := "/vehicles/" + ranger.ID.String()
	home := func(path, want string) {
		t.Helper()
		body := f.getOK(t, path)
		if !strings.Contains(body, "<h1>"+want+"</h1>") || strings.Contains(body, "My garage") || strings.Contains(body, "vehicle-grid") {
			t.Errorf("expected a single %s dashboard at %s", want, path)
		}
	}
	home("/", "Benz")
	for _, tc := range []struct{ section, target string }{{"home", id + "?view=home"}, {"schedule", id + "/reminders"}, {"records", id + "?view=records"}, {"costs", id + "?view=costs"}, {"warranty", id + "?view=warranty"}, {"forecast", id + "?view=forecast"}, {"https://example.com", "/"}} {
		w := f.postForm(t, id+"/select?section="+tc.section, nil, false)
		if w.Code != http.StatusSeeOther || w.Header().Get("Location") != tc.target {
			t.Errorf("switch %s: %d %s", tc.section, w.Code, w.Header().Get("Location"))
		}
	}
	home("/", "Ranger")
	home(id+"?view=home", "Ranger")
	home("/vehicles/"+first.ID.String()+"?view=home", "Benz")
	f.getOK(t, "/vehicles/"+first.ID.String())
	home("/?view=garage", "Ranger")
	for _, path := range []string{"/records", "/costs"} {
		if body := f.getOK(t, path); !strings.Contains(body, `href="`+id+`/reminders"`) || !strings.Contains(body, `action="`+id+`/select?section=`+path[1:]+`"`) {
			t.Errorf("%s lost selection or section", path)
		}
	}
	other, token, err := f.s.auth.Login(t.Context(), auth.Claims{Subject: "second", Email: "second@example.com", Name: "Second", EmailVerified: true})
	if err != nil || other.ID == f.user.ID {
		t.Fatal("second driver login failed", err)
	}
	req := httptest.NewRequest(http.MethodGet, "/", nil)
	req.AddCookie(&http.Cookie{Name: middleware.CookieName, Value: token})
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<h1>Benz</h1>") {
		t.Fatal("driver preference leaked")
	}
	f.postRedirect(t, id+"/archive", nil)
	home("/", "Benz")
	if w := f.postForm(t, id+"/select", nil, false); w.Code != http.StatusNotFound {
		t.Fatalf("archived select: %d", w.Code)
	}
	f.postRedirect(t, "/vehicles/"+first.ID.String()+"/archive", nil)
	if body := f.getOK(t, "/"); !strings.Contains(body, "No active vehicles") {
		t.Fatal("missing empty state after archive")
	}
}

func TestAllVehicleCostsAndAlerts(t *testing.T) {
	f := setup(t)
	a := createVehicleWithOdometer(t, f, "Benz", "165")
	b := createVehicleWithOdometer(t, f, "Ranger", "1459")
	oil := serviceTypeNamed(t, f, "Oil change")
	today := f.s.today()
	f.recordOn(t, a, oil, today, nil, i64p(1200))
	f.recordOn(t, b, oil, today.AddDate(-1, 0, 0), nil, i64p(5000))
	f.recordOn(t, b, oil, today, i64p(1459), i64p(3000))
	f.recordOn(t, b, oil, today, i64p(1459), nil)
	f.recordOn(t, b, oil, today.AddDate(0, 0, 1), nil, i64p(100))
	f.saveReminder(t, b, oil, model.Reminder{IntervalMiles: i64p(5000)})
	f.addReading(t, b, today, 8000)
	if body := f.getOK(t, "/"); !strings.Contains(body, "<h1>Benz</h1>") || !strings.Contains(body, "OVERDUE") || !strings.Contains(body, "Ranger · Oil change") {
		t.Error("Home should surface another vehicle's alert")
	}
	f.postRedirect(t, "/vehicles/"+b.ID.String()+"/archive", nil)
	body := f.getOK(t, "/costs")
	for _, want := range []string{"$42.00", "$93.00", "$81.00", "3 of 4", "Archived", "/vehicles/" + b.ID.String() + "?view=costs"} {
		if !strings.Contains(body, want) {
			t.Errorf("all costs missing %s", want)
		}
	}
}
