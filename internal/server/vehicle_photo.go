package server

import (
	"errors"
	"log/slog"
	"net/http"
	"path/filepath"
	"strings"

	"github.com/bitofbytes-io/carma/internal/metrics"
	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
)

// Reject invalid fields before saving any file. The caller can skip preset
// lookup too when the text fields are already invalid.
func (s *Server) invalidVehicle(w http.ResponseWriter, r *http.Request, v model.Vehicle, editing bool, validation string) bool {
	if validation == "" {
		return false
	}
	if r.MultipartForm != nil && len(r.MultipartForm.File["photo"]) != 0 {
		s.metrics.Upload(uploadVehiclePhoto, metrics.ResultRejected)
	}
	s.vehicleFormError(w, r, v, editing, validation)
	return true
}

func (s *Server) savePhoto(w http.ResponseWriter, r *http.Request, v model.Vehicle, editing bool) (string, bool) {
	file, _, err := r.FormFile("photo")
	if errors.Is(err, http.ErrMissingFile) {
		if v.Cover == "photo" && v.PhotoKey == "" {
			s.vehicleFormError(w, r, v, editing, "Upload a photo or select a scenic cover.")
			return "", false
		}
		return "", true
	}
	if err != nil {
		s.metrics.Upload(uploadVehiclePhoto, metrics.ResultFailure)
		s.fail(w, err)
		return "", false
	}
	defer func() { _ = file.Close() }()
	object, err := s.assets.Save(r.Context(), file, s.cfg.MaxUploadBytes)
	if err != nil {
		result := uploadResult(err)
		s.metrics.Upload(uploadVehiclePhoto, result)
		if result == metrics.ResultRejected {
			s.vehicleFormError(w, r, v, editing, "Photo must be JPEG, PNG, WebP, or HEIC and within the upload limit.")
		} else {
			s.fail(w, err)
		}
		return "", false
	}
	if !strings.HasPrefix(object.ContentType, "image/") {
		s.metrics.Upload(uploadVehiclePhoto, metrics.ResultRejected)
		s.deleteAsset(r, object.Key)
		s.vehicleFormError(w, r, v, editing, "Vehicle photo must be an image.")
		return "", false
	}
	return object.Key, true
}

func (s *Server) countPhoto(key, result string) {
	if key != "" {
		s.metrics.Upload(uploadVehiclePhoto, result)
	}
}

// deferPhotoCleanup keeps a new photo whose vehicle write failed: the write may
// have committed even when its result was not received. Orphan cleanup checks
// references before pruning retained uploads.
func deferPhotoCleanup(vehicleID uuid.UUID, photoKey string, err error) {
	if photoKey != "" {
		slog.Warn("vehicle photo cleanup deferred", "vehicle_id", vehicleID, "storage_key", photoKey, "error", err)
	}
}

func (s *Server) vehiclePhoto(response http.ResponseWriter, request *http.Request) {
	vehicle, err := s.getVehicle(request, s.today())
	if err != nil {
		s.notFound(response, err)
		return
	}
	if vehicle.PhotoKey == "" {
		http.NotFound(response, request)
		return
	}
	s.serveObject(response, request, vehicle.PhotoKey, filepath.Base(vehicle.PhotoKey), contentTypeForKey(vehicle.PhotoKey))
}
