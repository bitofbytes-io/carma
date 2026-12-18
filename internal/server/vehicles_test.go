package server

import (
	"bytes"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/auth"
	"github.com/bitofbytes-io/carma/internal/middleware"
	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
)

func TestVehicleCurrentOdometerCreateEditAndValidation(t *testing.T) {
	f := setup(t)
	b, ct := formBody(t, map[string]string{"nickname": "Ranger", "year": "2026", "make": "Ford", "model": "Ranger", "current_odometer": "842"}, "", nil)
	response := f.do(t, http.MethodPost, "/vehicles", b, ct)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body.String())
	}
	vehicles, _ := f.store.ListVehicles(t.Context(), false, f.s.today())
	if len(vehicles) != 1 || vehicles[0].CurrentOdometer == nil || *vehicles[0].CurrentOdometer != 842 || vehicles[0].LatestOdometer == nil || *vehicles[0].LatestOdometer != 842 {
		t.Fatalf("vehicle mileage not persisted: %+v", vehicles)
	}
	v := vehicles[0]

	for _, invalid := range []string{"-1", "1.5", "999999999999999999999"} {
		b, ct = formBody(t, map[string]string{"nickname": "Ranger", "current_odometer": invalid}, "", nil)
		response = f.do(t, http.MethodPost, "/vehicles/"+v.ID.String(), b, ct)
		if response.Code != http.StatusBadRequest || !strings.Contains(response.Body.String(), "Current odometer must be a nonnegative whole number.") || !strings.Contains(response.Body.String(), `value="`+invalid+`"`) {
			t.Fatalf("odometer %q status=%d body=%s", invalid, response.Code, response.Body.String())
		}
	}

	b, ct = formBody(t, map[string]string{"nickname": "Ranger", "current_odometer": "910"}, "", nil)
	response = f.do(t, http.MethodPost, "/vehicles/"+v.ID.String(), b, ct)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("edit status=%d body=%s", response.Code, response.Body.String())
	}
	updated, _ := f.store.GetVehicle(t.Context(), v.ID, f.s.today())
	if updated.CurrentOdometer == nil || *updated.CurrentOdometer != 910 || updated.LatestOdometer == nil || *updated.LatestOdometer != 910 {
		t.Fatalf("updated vehicle=%+v", updated)
	}
}

func TestVehicleValidationRerenderKeepsYearAndMileage(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	b, ct := formBody(t, map[string]string{"nickname": "   ", "year": "2021", "current_odometer": "61234"}, "", nil)
	response := f.do(t, http.MethodPost, "/vehicles/"+v.ID.String(), b, ct)
	body := response.Body.String()
	if response.Code != http.StatusBadRequest || !strings.Contains(body, "Nickname is required.") {
		t.Fatalf("status=%d body=%s", response.Code, body)
	}
	if !strings.Contains(body, `value="2021"`) || !strings.Contains(body, `value="61234"`) {
		t.Fatalf("validation rerender dropped year or mileage: %s", body)
	}
}

func TestVehicleEditShowsEffectiveRecordMileage(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	types, _ := f.store.ListServiceTypes(t.Context())
	odometer := int64(45123)
	_, _ = f.store.CreateRecord(t.Context(), model.Record{ID: uuid.New(), VehicleID: v.ID, ServiceTypeID: types[0].ID, CreatedBy: f.user.ID, OccurredOn: time.Date(2026, 7, 30, 0, 0, 0, 0, time.UTC), OdometerMiles: &odometer, CreatedAt: time.Now()}, nil, f.s.today())

	response := f.do(t, http.MethodGet, "/vehicles/"+v.ID.String()+"/edit", nil, "")
	body := response.Body.String()
	if response.Code != http.StatusOK || !strings.Contains(body, `name="current_odometer"`) || !strings.Contains(body, `value="45123"`) {
		t.Fatalf("edit form did not show effective mileage: %d %s", response.Code, body)
	}
}

func TestVehiclePhotoIsPreservedWithoutUploadAndReplacedWithUpload(t *testing.T) {
	f := setup(t)
	originalPhoto := []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10}
	b, ct := multipartFormBody(t, map[string]string{"nickname": "Outback"}, "photo", "original.jpg", originalPhoto)
	response := f.do(t, http.MethodPost, "/vehicles", b, ct)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("create status=%d body=%s", response.Code, response.Body.String())
	}
	vehicles, err := f.store.ListVehicles(t.Context(), false, f.s.today())
	if err != nil || len(vehicles) != 1 || vehicles[0].PhotoKey == "" {
		t.Fatalf("created vehicle photo not persisted: vehicles=%+v err=%v", vehicles, err)
	}
	vehicle := vehicles[0]
	originalKey := vehicle.PhotoKey

	b, ct = multipartFormBody(t, map[string]string{"nickname": "Updated Outback", "notes": "No replacement"}, "photo", "", nil)
	response = f.do(t, http.MethodPost, "/vehicles/"+vehicle.ID.String(), b, ct)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("no-upload update status=%d body=%s", response.Code, response.Body.String())
	}
	updated, err := f.store.GetVehicle(t.Context(), vehicle.ID, f.s.today())
	if err != nil || updated.PhotoKey != originalKey || updated.Nickname != "Updated Outback" {
		t.Fatalf("no-upload update did not preserve photo: vehicle=%+v err=%v", updated, err)
	}
	object, err := f.s.assets.Open(t.Context(), originalKey)
	if err != nil {
		t.Fatalf("preserved photo cannot be opened: %v", err)
	}
	preservedPhoto, readErr := io.ReadAll(object)
	closeErr := object.Close()
	if readErr != nil {
		t.Fatalf("preserved photo cannot be read: %v", readErr)
	}
	if closeErr != nil {
		t.Fatalf("closing preserved photo: %v", closeErr)
	}
	if !bytes.Equal(preservedPhoto, originalPhoto) {
		t.Fatalf("preserved photo content=%q, want %q", preservedPhoto, originalPhoto)
	}

	replacementPhoto := append([]byte("\x89PNG\r\n\x1a\n"), []byte("replacement")...)
	b, ct = multipartFormBody(t, map[string]string{"nickname": "Updated Outback", "notes": "Replacement"}, "photo", "replacement.png", replacementPhoto)
	response = f.do(t, http.MethodPost, "/vehicles/"+vehicle.ID.String(), b, ct)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("replacement update status=%d body=%s", response.Code, response.Body.String())
	}
	updated, err = f.store.GetVehicle(t.Context(), vehicle.ID, f.s.today())
	if err != nil || updated.PhotoKey == "" || updated.PhotoKey == originalKey {
		t.Fatalf("replacement photo not persisted: vehicle=%+v err=%v", updated, err)
	}
	if object, err = f.s.assets.Open(t.Context(), originalKey); err == nil {
		_ = object.Close()
		t.Fatalf("original photo remains after replacement at %q", originalKey)
	} else if !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("checking removed original photo: %v", err)
	}
	object, err = f.s.assets.Open(t.Context(), updated.PhotoKey)
	if err != nil {
		t.Fatalf("replacement photo cannot be opened: %v", err)
	}
	_ = object.Close()
	photoResponse := f.do(t, http.MethodGet, "/vehicles/"+vehicle.ID.String()+"/photo", nil, "")
	if photoResponse.Code != http.StatusOK || photoResponse.Header().Get("Content-Type") != "image/png" || !bytes.Equal(photoResponse.Body.Bytes(), replacementPhoto) {
		t.Fatalf("replacement photo response status=%d content-type=%q body=%q", photoResponse.Code, photoResponse.Header().Get("Content-Type"), photoResponse.Body.Bytes())
	}
}

func TestVehiclePhotoValidationRerenderUsesPersistedPhoto(t *testing.T) {
	upload := append([]byte("\x89PNG\r\n\x1a\n"), []byte("transient")...)
	for _, tc := range []struct {
		name  string
		photo []byte
	}{
		{name: "vehicle without existing photo"},
		{name: "vehicle with existing photo", photo: []byte{0xff, 0xd8, 0xff, 0xe0, 0x00, 0x10}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := setup(t)
			vehicle := createVehicle(t, f)
			if tc.photo != nil {
				stored, err := f.s.assets.Save(t.Context(), bytes.NewReader(tc.photo), 1024)
				if err != nil {
					t.Fatal(err)
				}
				vehicle.PhotoKey = stored.Key
				if _, _, err = f.store.UpdateVehicle(t.Context(), vehicle, f.s.today()); err != nil {
					t.Fatal(err)
				}
			}
			tracker := &trackingAssetStore{Store: f.s.assets}
			f.s.assets = tracker

			b, ct := multipartFormBody(t, map[string]string{"nickname": "Outback", "year": "invalid"}, "photo", "transient.png", upload)
			response := f.do(t, http.MethodPost, "/vehicles/"+vehicle.ID.String(), b, ct)
			body := response.Body.String()
			if response.Code != http.StatusBadRequest {
				t.Fatalf("status=%d body=%s", response.Code, body)
			}
			hasPhoto := tc.photo != nil
			for _, marker := range []string{`class="existing-photo"`, "This photo is already saved.", `/vehicles/` + vehicle.ID.String() + `/photo`} {
				if strings.Contains(body, marker) != hasPhoto {
					t.Fatalf("persisted photo marker %q present=%t, want %t: %s", marker, !hasPhoto, hasPhoto, body)
				}
			}
			if strings.Contains(body, "Optional. Add a photo of your vehicle.") == hasPhoto {
				t.Fatalf("no-photo guidance present=%t, want %t: %s", hasPhoto, !hasPhoto, body)
			}
			persisted, err := f.store.GetVehicle(t.Context(), vehicle.ID, f.s.today())
			if err != nil || persisted.PhotoKey != vehicle.PhotoKey {
				t.Fatalf("validation changed persisted photo: vehicle=%+v err=%v", persisted, err)
			}
			tracker.assertNoUpload(t)
			if hasPhoto {
				assertUploadExists(t, tracker, vehicle.PhotoKey)
			}
		})
	}
}

func TestArchivedVehiclesPageListsOnlyArchivedVehicles(t *testing.T) {
	f := setup(t)
	empty := f.getOK(t, "/vehicles/archived")
	if !strings.Contains(empty, "No archived vehicles.") {
		t.Fatalf("empty archived page: %s", empty)
	}
	v := createVehicle(t, f)
	if err := f.store.ArchiveVehicle(t.Context(), v.ID); err != nil {
		t.Fatal(err)
	}
	w := f.do(t, "GET", "/vehicles/archived", nil, "")
	body := w.Body.String()
	if w.Code != 200 || !strings.Contains(body, `<h1>Archived vehicles</h1>`) || !strings.Contains(body, `href="/vehicles/`+v.ID.String()+`"`) || strings.Contains(body, "No archived vehicles.") {
		t.Fatalf("archived page: %d %s", w.Code, body)
	}
	if strings.Contains(body, `class="filters"`) || strings.Contains(body, "Export CSV") {
		t.Fatalf("archived page rendered record controls: %s", body)
	}
}

func TestSharedGarageAndMobileInputs(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	svc := f.s.auth
	u2, token, e := svc.Login(t.Context(), auth.Claims{Subject: "second", Email: "second@example.com", Name: "Second", EmailVerified: true})
	if e != nil {
		t.Fatal(e)
	}
	req := httptest.NewRequest("GET", "http://example.com/vehicles/"+v.ID.String(), nil)
	req.AddCookie(&http.Cookie{Name: middleware.CookieName, Value: token})
	w := httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	if w.Code != 200 || !strings.Contains(w.Body.String(), "Dan&#39;s Outback") || !strings.Contains(w.Body.String(), "Export CSV") || u2.ID == f.user.ID {
		t.Fatalf("shared view failed: %d", w.Code)
	}
	req = httptest.NewRequest("GET", "http://example.com/vehicles/"+v.ID.String()+"/records/new", nil)
	req.AddCookie(f.cookie)
	w = httptest.NewRecorder()
	f.router.ServeHTTP(w, req)
	body := w.Body.String()
	if !strings.Contains(body, "capture=\"environment\"") || !strings.Contains(body, "multiple") || !strings.Contains(body, "viewport") {
		t.Fatal("mobile camera-capable form metadata missing")
	}
}

func TestStaleEditPreservesCheckInAndRejectsConflictingCorrections(t *testing.T) {
	f := setup(t)
	v := createVehicleWithOdometer(t, f, "Old", "10000")
	path := "/vehicles/" + v.ID.String()
	if !strings.Contains(f.getOK(t, path+"/edit"), `name="original_odometer" value="10000"`) {
		t.Fatal("missing original mileage")
	}
	f.addReading(t, v, f.s.today(), 12000)
	// A form opened before the hidden field existed must stay unversioned
	// even if the first submission fails an unrelated validation check.
	legacy := map[string]string{"nickname": "", "current_odometer": "10000"}
	body, ct := formBody(t, legacy, "", nil)
	if w := f.do(t, http.MethodPost, path, body, ct); w.Code != http.StatusBadRequest || strings.Contains(w.Body.String(), `name="original_odometer"`) {
		t.Fatalf("legacy edit acquired permission to lower mileage: %d", w.Code)
	}
	legacy["nickname"] = "Retry"
	body, ct = formBody(t, legacy, "", nil)
	if w := f.do(t, http.MethodPost, path, body, ct); w.Code != http.StatusConflict {
		t.Fatalf("unversioned retry returned %d", w.Code)
	}
	edit := func(name, miles string) int {
		b, ct := formBody(t, map[string]string{"nickname": name, "current_odometer": miles, "original_odometer": "10000"}, "", nil)
		return f.do(t, http.MethodPost, path, b, ct).Code
	}
	if code := edit("Renamed", "10000"); code != http.StatusSeeOther {
		t.Fatal(code)
	}
	if code := edit("Stale", "9000"); code != http.StatusConflict {
		t.Fatal(code)
	}
	got, err := f.store.GetVehicle(t.Context(), v.ID, f.s.today())
	if err != nil || got.Nickname != "Renamed" || got.LatestOdometer == nil || *got.LatestOdometer != 12000 {
		t.Fatalf("after edits: %+v %v", got, err)
	}
	f.editMileage(t, got, "11000")
	got, err = f.store.GetVehicle(t.Context(), v.ID, f.s.today())
	if err != nil || got.LatestOdometer == nil || *got.LatestOdometer != 11000 {
		t.Fatalf("fresh correction: %+v %v", got, err)
	}
}
