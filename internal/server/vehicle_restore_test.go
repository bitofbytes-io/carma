package server

import (
	"net/http"
	"strings"
	"testing"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
)

func TestRestoreVehicleReturnsArchivedVehicleToGarageWithHistory(t *testing.T) {
	f := setup(t)
	record, _ := createAttachment(t, f)
	v, err := f.store.GetVehicle(t.Context(), record.VehicleID, f.s.today())
	if err != nil {
		t.Fatal(err)
	}
	seeded := f.saveReminder(t, v, model.ServiceType{ID: record.ServiceTypeID}, model.Reminder{IntervalMonths: new(6)})
	remindersBefore, err := f.store.ListRemindersAsOf(t.Context(), &v.ID, true, f.s.today())
	if err != nil || len(remindersBefore) != 1 || remindersBefore[0].ID != seeded.ID {
		t.Fatalf("reminders=%v err=%v, want only %s", remindersBefore, err, seeded.ID)
	}
	if w := f.do(t, "POST", "/vehicles/"+v.ID.String()+"/archive", nil, ""); w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("archive: %d location=%q", w.Code, w.Header().Get("Location"))
	}

	restoreAction := `action="/vehicles/` + v.ID.String() + `/restore"`
	archivedPage := f.getOK(t, "/vehicles/archived")
	if !strings.Contains(archivedPage, restoreAction) || !strings.Contains(archivedPage, ">Restore</button>") {
		t.Fatalf("archived list has no restore button: %s", archivedPage)
	}
	detail := f.getOK(t, "/vehicles/"+v.ID.String())
	if !strings.Contains(detail, restoreAction) || !strings.Contains(detail, "Restore vehicle") {
		t.Fatalf("archived vehicle page has no restore button: %s", detail)
	}

	w := f.do(t, "POST", "/vehicles/"+v.ID.String()+"/restore", nil, "")
	if w.Code != http.StatusSeeOther || w.Header().Get("Location") != "/" {
		t.Fatalf("restore: %d location=%q", w.Code, w.Header().Get("Location"))
	}
	garage, err := f.store.ListVehicles(t.Context(), false, f.s.today())
	if err != nil || len(garage) != 1 || garage[0].ID != v.ID || garage[0].ArchivedAt != nil {
		t.Fatalf("garage after restore = %+v err=%v", garage, err)
	}
	if archived, err := f.store.ListVehicles(t.Context(), true, f.s.today()); err != nil || len(archived) != 0 {
		t.Fatalf("still archived: %+v err=%v", archived, err)
	}
	if body := f.getOK(t, "/"); !strings.Contains(body, `action="/vehicles/`+v.ID.String()+`/select?section=home"`) {
		t.Fatalf("garage does not list the restored vehicle: %s", body)
	}
	restored := f.do(t, "GET", "/vehicles/"+v.ID.String(), nil, "")
	if restored.Code != http.StatusOK {
		t.Fatal(restored.Code)
	}
	detail = restored.Body.String()
	if strings.Contains(detail, "/restore") || strings.Contains(detail, "This vehicle is archived") {
		t.Fatalf("restored vehicle page still looks archived: %s", detail)
	}
	records, err := f.store.ListRecords(t.Context(), model.RecordQuery{VehicleID: &v.ID})
	if err != nil || len(records) != 1 || records[0].ID != record.ID {
		t.Fatalf("records after restore = %+v err=%v", records, err)
	}
	remindersAfter, err := f.store.ListRemindersAsOf(t.Context(), &v.ID, true, f.s.today())
	if err != nil || len(remindersAfter) != 1 || remindersAfter[0].ID != seeded.ID {
		t.Fatalf("reminders after restore = %+v err=%v, want only %s", remindersAfter, err, seeded.ID)
	}
}

func TestRestoreVehicleHTMXRedirectsAndIsIdempotent(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	if err := f.store.ArchiveVehicle(t.Context(), v.ID); err != nil {
		t.Fatal(err)
	}
	for range 2 {
		response := f.postForm(t, "/vehicles/"+v.ID.String()+"/restore", nil, true)
		if response.Code != http.StatusOK || response.Header().Get("HX-Redirect") != "/" || response.Header().Get("Location") != "" {
			t.Fatalf("restore: status=%d hx-redirect=%q location=%q", response.Code, response.Header().Get("HX-Redirect"), response.Header().Get("Location"))
		}
	}
	if garage, _ := f.store.ListVehicles(t.Context(), false, f.s.today()); len(garage) != 1 {
		t.Fatalf("garage = %+v", garage)
	}
}

func TestArchiveAndRestoreVehicleUnknownOrMalformedIDIsNotFound(t *testing.T) {
	f := setup(t)
	for _, action := range []string{"archive", "restore"} {
		for _, id := range []string{uuid.NewString(), "not-a-uuid"} {
			path := "/vehicles/" + id + "/" + action
			if w := f.do(t, "POST", path, nil, ""); w.Code != http.StatusNotFound {
				t.Errorf("POST %s: %d", path, w.Code)
			}
		}
	}
}
