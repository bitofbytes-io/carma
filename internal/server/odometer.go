package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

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
	form := ui.OdometerForm{Return: "dashboard", Value: strings.TrimSpace(request.FormValue("odometer_miles"))}
	if request.FormValue("return") == "vehicle" {
		form.Return = "vehicle"
	}
	now, today := s.nowAndToday()
	miles, err := model.ParseOdometerMiles(form.Value)
	if err != nil {
		if form.Vehicle, err = s.store.GetVehicle(request.Context(), id, today); err != nil {
			s.notFound(response, err)
			return
		}
		form.Error = "Mileage must be a nonnegative whole number."
		s.odometerFormError(response, request, form, http.StatusBadRequest, today)
		return
	}
	// The reading, the refreshed card, and the forecast share one household date.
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
		s.odometerFormError(response, request, form, http.StatusConflict, today)
		return
	}
	if err != nil {
		s.notFound(response, err)
		return
	}
	if form.Return == "vehicle" {
		redirectAfterPost(response, request, "/vehicles/"+id.String())
		return
	}
	if !isHTMX(request) {
		http.Redirect(response, request, "/", http.StatusSeeOther)
		return
	}
	var data ui.PageData
	if data.OdometerForm.Vehicle, err = s.dashboardVehicle(request.Context(), vehicle, today); err != nil {
		s.fail(response, err)
		return
	}
	data.OdometerForm.Return = "dashboard"
	// The garage also shows a summary of its featured vehicle. Refresh it
	// alongside the card only when the updated reading belongs to that car.
	if featured := request.Header.Get("X-Carma-Featured"); featured == id.String() {
		data.Vehicle = data.OdometerForm.Vehicle
		if err = s.loadSpotlight(request.Context(), &data, today); err != nil {
			s.fail(response, err)
			return
		}
	} else if featured != "" {
		data.View = "featured"
	}
	if err = s.loadAttention(request.Context(), &data, today); err != nil {
		s.fail(response, err)
		return
	}

	s.renderNamed(response, "dashboard", "odometer-update", data)
}

// odometerFormError shows a rejected mileage update. htmx only swaps successful
// responses, so its inline error is sent with 200; other browsers get a page.
func (s *Server) odometerFormError(response http.ResponseWriter, request *http.Request, form ui.OdometerForm, status int, today time.Time) {
	if isHTMX(request) {
		if form.Return == "vehicle" {
			s.renderNamed(response, "vehicle", "odometer-form", form)
			return
		}
		vehicle, err := s.dashboardVehicle(request.Context(), form.Vehicle, today)
		if err != nil {
			s.fail(response, err)
			return
		}
		form.Vehicle = vehicle
		s.renderNamed(response, "dashboard", "vehicle-card", form)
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

// dashboardVehicle reloads vehicle as the dashboard lists it, with its last
// record through today, falling back to vehicle when it is not listed there.
func (s *Server) dashboardVehicle(ctx context.Context, vehicle model.Vehicle, today time.Time) (model.Vehicle, error) {
	card, err := s.store.DashboardVehicle(ctx, vehicle.ID, today)
	if errors.Is(err, repository.ErrNotFound) {
		return vehicle, nil
	}
	return card, err
}
