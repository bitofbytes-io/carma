package server

import (
	"context"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/assets"
	"github.com/bitofbytes-io/carma/internal/metrics"
	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/repository"
	"github.com/google/uuid"
)

// writeErrorStore fails the writes that persist uploads, optionally after
// committing them and canceling the request.
type writeErrorStore struct {
	repository.Store
	persist bool
	err     error
	cancel  context.CancelFunc
	called  bool
}

func (s *writeErrorStore) fail(commit func() error) error {
	s.called = true
	if s.persist {
		if err := commit(); err != nil {
			return err
		}
	}
	if s.cancel != nil {
		s.cancel()
	}
	return s.err
}

func (s *writeErrorStore) CreateVehicle(ctx context.Context, vehicle model.Vehicle, reminders []model.Reminder) (model.Vehicle, error) {
	return vehicle, s.fail(func() error {
		_, err := s.Store.CreateVehicle(ctx, vehicle, reminders)
		return err
	})
}

func (s *writeErrorStore) UpdateVehicle(ctx context.Context, vehicle model.Vehicle, today time.Time) (model.Vehicle, string, error) {
	return vehicle, "", s.fail(func() error {
		_, _, err := s.Store.UpdateVehicle(ctx, vehicle, today)
		return err
	})
}

func (s *writeErrorStore) CreateRecord(ctx context.Context, record model.Record, attachments []model.Attachment, today time.Time) (model.Record, error) {
	return record, s.fail(func() error {
		_, err := s.Store.CreateRecord(ctx, record, attachments, today)
		return err
	})
}

func (s *writeErrorStore) AddAttachments(ctx context.Context, recordID uuid.UUID, attachments []model.Attachment) error {
	return s.fail(func() error { return s.Store.AddAttachments(ctx, recordID, attachments) })
}

func recordFields(t *testing.T, f fixture) (model.Vehicle, map[string]string) {
	t.Helper()
	vehicle := createVehicle(t, f)
	types, err := f.store.ListServiceTypes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return vehicle, map[string]string{"occurred_on": "2026-07-30", "service_type_id": types[0].ID.String()}
}

// A write that fails or is canceled may still have committed, so the upload
// stays on disk; cleanup later keeps it only if the database references it.
func TestUploadRetainedAfterPersistenceError(t *testing.T) {
	photo := []namedFile{{"new.png", []byte("\x89PNG\r\n\x1a\nnew")}}
	receipts := []namedFile{{"first.pdf", []byte("%PDF-1.7\nfirst")}, {"second.pdf", []byte("%PDF-1.7\nsecond")}}
	operations := []struct {
		name, kind, fileField string
		files                 []namedFile
		// prepare returns the request path and fields, plus any stored photo
		// the failed write must not delete.
		prepare func(t *testing.T, f fixture) (path string, fields map[string]string, kept string)
	}{
		{"create vehicle", "vehicle_photo", "photo", photo, func(t *testing.T, f fixture) (string, map[string]string, string) {
			return "/vehicles", map[string]string{"nickname": "Updated"}, ""
		}},
		{"update vehicle", "vehicle_photo", "photo", photo, func(t *testing.T, f fixture) (string, map[string]string, string) {
			old := createVehicle(t, f)
			stored, err := f.s.assets.Save(t.Context(), strings.NewReader("\x89PNG\r\n\x1a\nold"), 1024)
			if err != nil {
				t.Fatal(err)
			}
			old.PhotoKey = stored.Key
			if _, _, err = f.store.UpdateVehicle(t.Context(), old, f.s.today()); err != nil {
				t.Fatal(err)
			}
			return "/vehicles/" + old.ID.String(), map[string]string{"nickname": "Updated"}, stored.Key
		}},
		{"create record", "receipt", "receipts", receipts, func(t *testing.T, f fixture) (string, map[string]string, string) {
			vehicle, fields := recordFields(t, f)
			return "/vehicles/" + vehicle.ID.String() + "/records", fields, ""
		}},
		{"add attachments", "receipt", "receipts", receipts, func(t *testing.T, f fixture) (string, map[string]string, string) {
			existing, _ := createAttachment(t, f)
			return "/records/" + existing.ID.String() + "/attachments", nil, ""
		}},
	}
	outcome := map[bool]string{false: "failed", true: "committed"}
	failure := map[bool]string{false: "connection error", true: "canceled request"}
	for _, operation := range operations {
		for _, persist := range []bool{false, true} {
			for _, canceled := range []bool{false, true} {
				t.Run(operation.name+"/"+outcome[persist]+"/"+failure[canceled], func(t *testing.T) {
					f := setup(t)
					localAssets := f.s.assets.(*assets.LocalStore)
					path, fields, kept := operation.prepare(t, f)
					tracker := &trackingAssetStore{Store: localAssets}
					f.s.assets = tracker
					writeStore := &writeErrorStore{Store: f.store, persist: persist, err: errors.New("connection lost")}
					f.s.store = writeStore
					m := metrics.New()
					f.s.EnableMetrics(m)
					body, contentType := multipartFormBodyFiles(t, fields, operation.fileField, operation.files)
					request := httptest.NewRequest(http.MethodPost, "http://example.com"+path, body)
					request.Header.Set("Content-Type", contentType)
					if canceled {
						ctx, cancel := context.WithCancel(request.Context())
						defer cancel()
						request = request.WithContext(ctx)
						writeStore.cancel = cancel
						writeStore.err = context.Canceled
					}
					response := f.serve(request)
					if response.Code != http.StatusInternalServerError || !writeStore.called {
						t.Fatalf("status=%d called=%t body=%s", response.Code, writeStore.called, response.Body.String())
					}
					if len(tracker.savedKeys) != len(operation.files) || tracker.deletedKey != "" {
						t.Fatalf("saved=%q deleted=%q, want %d saves and no deletes", tracker.savedKeys, tracker.deletedKey, len(operation.files))
					}
					assertUploadCounts(t, m, operation.kind, 0, len(operation.files), 0)
					if kept != "" {
						assertUploadExists(t, tracker, kept)
					}
					if persist && operation.kind == "vehicle_photo" {
						vehicles, err := f.store.ListVehicles(t.Context(), false, f.s.today())
						if err != nil || len(vehicles) != 1 || vehicles[0].PhotoKey != tracker.savedKeys[0] {
							t.Fatalf("want one active vehicle with photo %q, vehicles=%+v err=%v", tracker.savedKeys[0], vehicles, err)
						}
					}

					keys, err := f.store.ListReferencedAssetKeys(t.Context())
					if err != nil {
						t.Fatal(err)
					}
					referenced := make(map[string]struct{}, len(keys))
					for _, key := range keys {
						referenced[key] = struct{}{}
					}
					for _, key := range tracker.savedKeys {
						assertUploadExists(t, tracker, key)
						if _, ok := referenced[key]; ok != persist {
							t.Fatalf("upload %q referenced=%t, want %t", key, ok, persist)
						}
					}
					if _, ok := referenced[kept]; kept != "" && !persist && !ok {
						t.Fatalf("failed update dropped photo %q: referenced=%q", kept, keys)
					}

					// After the retention period, existing cleanup preserves a committed
					// upload and removes uploads whose writes never committed.
					if _, err := localAssets.Prune(t.Context(), referenced, time.Now().Add(time.Hour)); err != nil {
						t.Fatal(err)
					}
					for _, key := range tracker.savedKeys {
						if persist {
							assertUploadExists(t, tracker, key)
						} else {
							assertUploadMissing(t, tracker, key)
						}
					}
				})
			}
		}
	}
}

func TestInvalidReceiptUploadCleansSavedFilesWithoutWriting(t *testing.T) {
	f := setup(t)
	vehicle, fields := recordFields(t, f)
	m := metrics.New()
	f.s.EnableMetrics(m)
	tracker := &trackingAssetStore{Store: f.s.assets}
	f.s.assets = tracker
	writeStore := &writeErrorStore{Store: f.store, err: errors.New("must not write")}
	f.s.store = writeStore
	body, contentType := multipartFormBodyFiles(t, fields, "receipts", []namedFile{{"good.pdf", []byte("%PDF-1.7\nreceipt")}, {"bad.txt", []byte("not a receipt")}})
	response := f.do(t, http.MethodPost, "/vehicles/"+vehicle.ID.String()+"/records", body, contentType)
	if response.Code != http.StatusBadRequest || writeStore.called {
		t.Fatalf("status=%d called=%t", response.Code, writeStore.called)
	}
	tracker.assertSingleUploadDeleted(t)
	assertUploadCounts(t, m, "receipt", 0, 0, 2)
}

type fullDisk struct{ assets.Store }

func (fullDisk) Save(context.Context, io.Reader, int64) (assets.Object, error) {
	return assets.Object{}, errors.New("write /private/mount/temporary/upload: no space left")
}

func TestUploadStorageFailureReturnsGenericServerError(t *testing.T) {
	f := setup(t)
	record, _ := createAttachment(t, f)
	fields := map[string]string{"occurred_on": "2026-07-30", "service_type_id": record.ServiceTypeID.String()}
	f.s.assets = fullDisk{f.s.assets}
	for _, tc := range []struct {
		path, field string
		values      map[string]string
	}{
		{"/vehicles/" + record.VehicleID.String() + "/records", "receipts", fields},
		{"/records/" + record.ID.String() + "/attachments", "receipts", nil},
		{"/vehicles", "photo", map[string]string{"nickname": "Wagon"}},
	} {
		body, contentType := multipartFormBodyFiles(t, tc.values, tc.field, []namedFile{{"new.png", []byte("\x89PNG\r\n\x1a\nnew")}})
		w := f.do(t, http.MethodPost, tc.path, body, contentType)
		if w.Code != http.StatusInternalServerError || strings.Contains(w.Body.String(), "/private/mount/") {
			t.Errorf("%s: %d %s", tc.path, w.Code, w.Body.String())
		}
	}
}
