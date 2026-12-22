package server

import (
	"errors"
	"fmt"
	"net/http"
	"strings"

	"github.com/bitofbytes-io/carma/internal/middleware"
	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/repository"
	"github.com/bitofbytes-io/carma/internal/ui"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// addOdometerReading records a quick mileage check-in from the dashboard or
// vehicle page. A reading below the latest mileage needs confirm=1.
func (s *Server) addOdometerReading(response http.ResponseWriter, request *http.Request) {
	id, err := uuid.Parse(chi.URLParam(request, "vehicleID"))
	if err != nil {
		http.NotFound(response, request)
		return
	}
	if err = request.ParseForm(); err != nil {
		http.Error(response, "Invalid form", http.StatusBadRequest)
		return
	}
	// The Home menu uses the existing vehicle form contract on older replicas.
	// A legacy dashboard form, however, targets a now-removed vehicle card.
	form := ui.OdometerForm{Return: "vehicle", Value: strings.TrimSpace(request.FormValue("odometer_miles"))}
	if request.PostForm.Get("return") == "vehicle" && request.PostForm.Get("home") == "1" {
		form.Return = "dashboard"
	}
	now, today := s.nowAndToday()
	miles, err := model.ParseOdometerMiles(form.Value)
	if err != nil {
		if form.Vehicle, err = s.store.GetVehicle(request.Context(), id, today); err != nil {
			s.notFound(response, err)
			return
		}
		form.Error = "Mileage must be a nonnegative whole number."
		s.odometerFormError(response, request, form, http.StatusBadRequest)
		return
	}
	// The reading, summary and forecast share one household date.
	vehicle, err := s.store.AddOdometerReading(request.Context(), model.OdometerReading{
		ID:            uuid.New(),
		VehicleID:     id,
		ReadOn:        today,
		OdometerMiles: miles,
		CreatedBy:     middleware.User(request).ID,
		CreatedAt:     now,
	}, request.FormValue("confirm") == "1")
	if errors.Is(err, repository.ErrOdometerBelowLatest) {
		form.Vehicle = vehicle
		form.Confirm = true
		form.Error = fmt.Sprintf("That's lower than the latest %d mi. Save anyway to keep it in the history; the vehicle stays at %d mi.", *vehicle.LatestOdometer, *vehicle.LatestOdometer)
		s.odometerFormError(response, request, form, http.StatusConflict)
		return
	}
	if err != nil {
		s.notFound(response, err)
		return
	}
	if form.Return == "vehicle" {
		target := "/"
		if request.PostForm.Get("return") == "vehicle" {
			target = "/vehicles/" + id.String()
		}
		redirectAfterPost(response, request, target)
		return
	}
	if !isHTMX(request) {
		redirectAfterPost(response, request, "/vehicles/"+id.String()+"?view=home")
		return
	}
	data := ui.PageData{Vehicle: vehicle, OdometerForm: ui.OdometerForm{Vehicle: vehicle, Return: "dashboard"}}
	s.trySpotlight(request.Context(), &data, today)
	if err = s.loadAttention(request.Context(), &data, today); err != nil {
		// The reading committed. Refresh instead of inviting a duplicate POST.
		redirectAfterPost(response, request, "/vehicles/"+id.String()+"?view=home")
		return
	}
	response.Header().Set("HX-Retarget", "#home-mileage")
	s.renderNamed(response, "dashboard", "odometer-update", data)
}

// odometerFormError shows a rejected mileage update. htmx only swaps successful
// responses, so its inline error is sent with 200; other browsers get a page.
func (s *Server) odometerFormError(response http.ResponseWriter, request *http.Request, form ui.OdometerForm, status int) {
	if isHTMX(request) {
		if request.PostForm.Get("return") == "dashboard" {
			// Keep the legacy card intact and replace just its inline form.
			response.Header().Set("HX-Retarget", "#vehicle-card-"+form.Vehicle.ID.String()+" .odometer-form")
		}
		s.renderNamed(response, "vehicle", "odometer-form", form)
		return
	}
	data, err := s.base(request, "Update mileage")
	if err != nil {
		s.fail(response, err)
		return
	}
	data.OdometerForm = form
	s.render(response, status, "odometer", data)
}
