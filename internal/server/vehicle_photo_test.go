package server

import (
	"context"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/metrics"
	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/repository"
)

func TestInvalidNewVehicleSkipsUploadAndDatabaseWrite(t *testing.T) {
	f := setup(t)
	m := metrics.New()
	f.s.EnableMetrics(m)
	tracker := &trackingAssetStore{Store: f.s.assets}
	f.s.assets = tracker
	writeStore := &writeErrorStore{Store: f.store, err: errors.New("must not write")}
	f.s.store = writeStore
	body, contentType := multipartFormBody(t, map[string]string{"nickname": ""}, "photo", "new.png", []byte("\x89PNG\r\n\x1a\nnew"))
	response := f.do(t, http.MethodPost, "/vehicles", body, contentType)
	if response.Code != http.StatusBadRequest || writeStore.called {
		t.Fatalf("status=%d called=%t", response.Code, writeStore.called)
	}
	tracker.assertNoUpload(t)
	assertUploadCounts(t, m, "vehicle_photo", 0, 0, 1)
}

func TestUnreadableVehiclePhotoIsReportedNotSkipped(t *testing.T) {
	f := setup(t)
	m := metrics.New()
	f.s.EnableMetrics(m)
	writeStore := &writeErrorStore{Store: f.store, err: errors.New("must not write")}
	f.s.store = writeStore
	body, contentType := multipartFormBody(t, map[string]string{"nickname": "Outback"}, "photo", "car.png", []byte("\x89PNG\r\n\x1a\ncar"))
	request := httptest.NewRequest(http.MethodPost, "http://example.com/vehicles", body)
	request.Header.Set("Content-Type", contentType)
	if err := request.ParseMultipartForm(1 << 20); err != nil {
		t.Fatal(err)
	}
	// The otherwise valid submission's photo can no longer be opened.
	request.MultipartForm.File["photo"][0] = &multipart.FileHeader{Filename: "car.png", Size: 1}
	response := f.serve(request)
	if response.Code != http.StatusInternalServerError || writeStore.called {
		t.Fatalf("status=%d called=%t body=%s", response.Code, writeStore.called, response.Body.String())
	}
	if !strings.Contains(response.Body.String(), "Something went wrong") {
		t.Fatalf("missing photo error: %s", response.Body.String())
	}
	assertUploadCounts(t, m, "vehicle_photo", 0, 1, 0)
}

// concurrentPhotoStore replaces the vehicle's photo after the handler has
// loaded the vehicle and before its own update runs.
type concurrentPhotoStore struct {
	repository.Store
	concurrentKey string
}

func (s *concurrentPhotoStore) UpdateVehicle(ctx context.Context, vehicle model.Vehicle, today time.Time) (model.Vehicle, string, error) {
	concurrent := vehicle
	concurrent.PhotoKey = s.concurrentKey
	if _, _, err := s.Store.UpdateVehicle(ctx, concurrent, today); err != nil {
		return vehicle, "", err
	}
	return s.Store.UpdateVehicle(ctx, vehicle, today)
}

func TestVehicleEditWithoutUploadKeepsConcurrentlyReplacedPhoto(t *testing.T) {
	f := setup(t)
	m := metrics.New()
	f.s.EnableMetrics(m)
	vehicle := createVehicle(t, f)
	original, err := f.s.assets.Save(t.Context(), strings.NewReader("\x89PNG\r\n\x1a\noriginal"), 1024)
	if err != nil {
		t.Fatal(err)
	}
	vehicle.PhotoKey = original.Key
	if _, _, err = f.store.UpdateVehicle(t.Context(), vehicle, f.s.today()); err != nil {
		t.Fatal(err)
	}
	concurrent, err := f.s.assets.Save(t.Context(), strings.NewReader("\x89PNG\r\n\x1a\nconcurrent"), 1024)
	if err != nil {
		t.Fatal(err)
	}
	tracker := &trackingAssetStore{Store: f.s.assets}
	f.s.assets = tracker
	f.s.store = &concurrentPhotoStore{Store: f.store, concurrentKey: concurrent.Key}

	body, contentType := multipartFormBody(t, map[string]string{"nickname": "Renamed"}, "photo", "", nil)
	response := f.do(t, http.MethodPost, "/vehicles/"+vehicle.ID.String(), body, contentType)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("status=%d body=%s", response.Code, response.Body.String())
	}
	persisted, err := f.store.GetVehicle(t.Context(), vehicle.ID, f.s.today())
	if err != nil || persisted.PhotoKey != concurrent.Key || persisted.Nickname != "Renamed" {
		t.Fatalf("stale edit changed photo: vehicle=%+v err=%v", persisted, err)
	}
	if tracker.deletedKey != "" {
		t.Fatalf("edit without upload deleted %q", tracker.deletedKey)
	}
	assertUploadExists(t, tracker, concurrent.Key)
	assertUploadCounts(t, m, "vehicle_photo", 0, 0, 0)
}
