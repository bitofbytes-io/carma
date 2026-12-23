package server

import (
	"context"
	"errors"
	"net/http"
	"time"

	"github.com/bitofbytes-io/carma/internal/metrics"
	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/repository"
	"github.com/bitofbytes-io/carma/internal/ui"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func (s *Server) archivedVehicles(response http.ResponseWriter, request *http.Request) {
	data, err := s.base(request, "Archived vehicles")
	if err != nil {
		s.fail(response, err)
		return
	}
	data.Vehicles, err = s.store.ListVehicles(request.Context(), true, s.today())
	if err != nil {
		s.fail(response, err)
		return
	}
	s.render(response, http.StatusOK, "archived", data)
}

func (s *Server) newVehicle(response http.ResponseWriter, request *http.Request) {
	data, err := s.base(request, "Add vehicle")
	if err != nil {
		s.fail(response, err)
		return
	}
	data.ReminderPresets = ui.ReminderPresets(nil)
	s.render(response, http.StatusOK, "vehicle-form", data)
}

func (s *Server) editVehicle(response http.ResponseWriter, request *http.Request) {
	vehicle, err := s.getVehicle(request, s.today())
	if err != nil {
		s.notFound(response, err)
		return
	}
	data, err := s.base(request, "Edit "+vehicle.Nickname)
	if err != nil {
		s.fail(response, err)
		return
	}
	data.Editing = true
	// Show the effective latest mileage in the editable field, including mileage
	// known only from historical records on vehicles created before this field.
	vehicle.CurrentOdometer = vehicle.LatestOdometer
	data.Vehicle = vehicle
	s.render(response, http.StatusOK, "vehicle-form", data)
}

func (s *Server) createVehicle(response http.ResponseWriter, request *http.Request) {
	if err := s.parseMultipart(response, request, 8<<20); err != nil {
		s.multipartError(response, err)
		return
	}
	vehicle, validation := vehicleFromForm(request)
	if s.invalidVehicle(response, request, vehicle, false, validation) {
		return
	}
	vehicle.ID = uuid.New()
	now, today := s.nowAndToday()
	vehicle.CreatedAt = now
	vehicle.UpdatedAt = now
	vehicle.CurrentOdometerOn = &today
	reminders, err := s.presetReminders(request.Context(), vehicle, request.Form["reminder_preset"])
	if err != nil {
		s.fail(response, err)
		return
	}
	photoKey, ok := s.savePhoto(response, request, vehicle, false)
	if !ok {
		return
	}
	vehicle.PhotoKey = photoKey
	created, err := s.store.CreateVehicle(request.Context(), vehicle, reminders)
	if err != nil {
		s.countPhoto(photoKey, metrics.ResultFailure)
		deferPhotoCleanup(vehicle.ID, photoKey, err)
		s.fail(response, err)
		return
	}
	s.countPhoto(photoKey, metrics.ResultSuccess)
	s.checkRecallsSoon(created, nil)
	http.Redirect(response, request, "/vehicles/"+vehicle.ID.String(), http.StatusSeeOther)
}

func (s *Server) updateVehicle(response http.ResponseWriter, request *http.Request) {
	if err := s.parseMultipart(response, request, 8<<20); err != nil {
		s.multipartError(response, err)
		return
	}
	now, today := s.nowAndToday()
	old, err := s.getVehicle(request, today)
	if err != nil {
		s.notFound(response, err)
		return
	}
	vehicle, validation := vehicleFromForm(request)
	vehicle.ID = old.ID
	// Copied values are for redisplaying validation errors only. The database
	// keeps the latest values for omitted fields when applying the edit.
	vehicle.KeepPlanMiles = !request.PostForm.Has("plan_miles")
	vehicle.KeepMaintenanceMiles = !request.PostForm.Has("maintenance_miles")
	if vehicle.KeepPlanMiles {
		vehicle.Plan.UntilMiles = old.Plan.UntilMiles
	}
	if vehicle.KeepMaintenanceMiles {
		vehicle.Maintenance.UntilMiles = old.Maintenance.UntilMiles
	}
	vehicle.KeepPlanPrice = !request.PostForm.Has("plan_price")
	vehicle.KeepPlanStart = !request.PostForm.Has("plan_start")
	vehicle.KeepPlanEnd = !request.PostForm.Has("plan_end")
	vehicle.KeepMaintenancePrice = !request.PostForm.Has("maintenance_price")
	vehicle.KeepMaintenanceStart = !request.PostForm.Has("maintenance_start")
	vehicle.KeepMaintenanceEnd = !request.PostForm.Has("maintenance_end")
	if vehicle.KeepMaintenancePrice {
		vehicle.Maintenance.Price = old.Maintenance.Price
	}
	if vehicle.KeepMaintenanceStart {
		vehicle.Maintenance.Start = old.Maintenance.Start
	}
	if vehicle.KeepMaintenanceEnd {
		vehicle.Maintenance.End = old.Maintenance.End
	}
	vehicle.KeepCover = !request.PostForm.Has("cover")
	if vehicle.KeepPlanPrice {
		vehicle.Plan.Price = old.Plan.Price
	}
	if vehicle.KeepPlanStart {
		vehicle.Plan.Start = old.Plan.Start
	}
	if vehicle.KeepPlanEnd {
		vehicle.Plan.End = old.Plan.End
	}
	if vehicle.KeepCover {
		vehicle.Cover = old.Cover
	}
	vehicle.CreatedAt = old.CreatedAt
	if request.PostForm.Has("original_odometer") {
		vehicle.LatestOdometer, err = optionalMileage(request.FormValue("original_odometer"))
		if err != nil {
			http.Error(response, "Invalid original mileage", http.StatusBadRequest)
			return
		}
	} else {
		// A form opened before the mileage guard was deployed cannot safely
		// authorize a decrease. A missing field leaves mileage alone.
		vehicle.LatestOdometer = old.LatestOdometer
		if !request.PostForm.Has("current_odometer") {
			vehicle.CurrentOdometer = old.LatestOdometer
		}
		if validation == "" && old.LatestOdometer != nil && (vehicle.CurrentOdometer == nil || *vehicle.CurrentOdometer < *old.LatestOdometer) {
			http.Error(response, "Reload this vehicle before lowering its mileage.", http.StatusConflict)
			return
		}
	}
	vehicle.UpdatedAt = now
	vehicle.CurrentOdometerOn = &today
	vehicle.PhotoKey = old.PhotoKey
	if s.invalidVehicle(response, request, vehicle, true, validation) {
		return
	}
	photoKey, ok := s.savePhoto(response, request, vehicle, true)
	if !ok {
		return
	}
	// An empty key keeps whatever photo is stored now, which may be newer than
	// the one loaded above.
	vehicle.PhotoKey = photoKey
	updated, replacedKey, err := s.store.UpdateVehicle(request.Context(), vehicle, today)
	if errors.Is(err, repository.ErrMileageChanged) || errors.Is(err, repository.ErrPlanDates) {
		if photoKey != "" {
			s.deleteAsset(request, photoKey)
			s.metrics.Upload(uploadVehiclePhoto, metrics.ResultRejected)
		}
		if errors.Is(err, repository.ErrPlanDates) {
			http.Error(response, "Coverage cannot end before it starts. Reload the vehicle to check both dates.", http.StatusConflict)
		} else {
			http.Error(response, "The mileage has changed. Reload this vehicle before correcting it.", http.StatusConflict)
		}
		return
	}
	if err != nil {
		s.countPhoto(photoKey, metrics.ResultFailure)
		deferPhotoCleanup(vehicle.ID, photoKey, err)
		s.notFound(response, err)
		return
	}
	if replacedKey != "" {
		s.deleteAsset(request, replacedKey)
	}
	s.countPhoto(photoKey, metrics.ResultSuccess)
	s.checkRecallsSoon(updated, &old)
	http.Redirect(response, request, "/vehicles/"+vehicle.ID.String(), http.StatusSeeOther)
}

func (s *Server) setVehicleArchived(update func(repository.Store, context.Context, uuid.UUID) error) http.HandlerFunc {
	return func(response http.ResponseWriter, request *http.Request) {
		id, err := uuid.Parse(chi.URLParam(request, "vehicleID"))
		if err != nil {
			http.NotFound(response, request)
			return
		}
		if err := update(s.store, request.Context(), id); err != nil {
			s.notFound(response, err)
			return
		}
		redirectAfterPost(response, request, "/")
	}
}

func (s *Server) getVehicle(request *http.Request, today time.Time) (model.Vehicle, error) {
	id, err := uuid.Parse(chi.URLParam(request, "vehicleID"))
	if err != nil {
		return model.Vehicle{}, repository.ErrNotFound
	}
	return s.store.GetVehicle(request.Context(), id, today)
}
