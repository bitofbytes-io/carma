package server

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/reminder"
	"github.com/bitofbytes-io/carma/internal/repository"
	"github.com/bitofbytes-io/carma/internal/ui"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func (s *Server) remindersPage(response http.ResponseWriter, request *http.Request) {
	today := s.today()
	vehicle, err := s.getVehicle(request, today)
	if err != nil {
		s.notFound(response, err)
		return
	}
	s.writeReminders(response, request, vehicle, today, "", uuid.Nil)
}

func (s *Server) upsertReminder(response http.ResponseWriter, request *http.Request) {
	now, today := s.nowAndToday()
	vehicle, err := s.getVehicle(request, today)
	if err != nil {
		s.notFound(response, err)
		return
	}
	if err = request.ParseForm(); err != nil {
		http.Error(response, "Invalid form", 400)
		return
	}
	serviceTypeID, err := uuid.Parse(request.FormValue("service_type_id"))
	if err != nil {
		s.writeReminders(response, request, vehicle, today, "Service type is required", uuid.Nil)
		return
	}
	months, monthsErr := optionalPositiveInt(request.FormValue("months"))
	miles, milesErr := optionalPositiveInt64(request.FormValue("miles"))
	if monthsErr != nil || milesErr != nil || (months == nil && miles == nil) {
		s.writeReminders(response, request, vehicle, today, "Set a positive month or mileage interval", uuid.Nil)
		return
	}
	savedReminder := newReminder(vehicle.ID, serviceTypeID, months, miles, vehicle.LatestOdometer, now)
	savedReminder.Enabled = request.FormValue("enabled") == "true"
	_, err = s.store.UpsertReminder(request.Context(), savedReminder)
	if errors.Is(err, repository.ErrNotFound) {
		s.writeReminders(response, request, vehicle, today, "Choose an existing service type.", uuid.Nil)
		return
	}
	if err != nil {
		s.fail(response, err)
		return
	}
	s.reminderChanged(response, request, vehicle, today)
}

func newReminder(vehicleID, typeID uuid.UUID, months *int, miles, odometer *int64, now time.Time) model.Reminder {
	return model.Reminder{
		ID: uuid.New(), VehicleID: vehicleID, ServiceTypeID: typeID,
		IntervalMonths: months, IntervalMiles: miles, Enabled: true,
		StartingOdometer: odometer, StartingOdometerPending: miles != nil && odometer == nil,
		CreatedAt: now, UpdatedAt: now,
	}
}

func (s *Server) snoozeReminder(response http.ResponseWriter, request *http.Request) {
	now, today := s.nowAndToday()
	vehicle, err := s.getVehicle(request, today)
	if err != nil {
		s.notFound(response, err)
		return
	}
	id, err := uuid.Parse(chi.URLParam(request, "reminderID"))
	if err != nil {
		http.NotFound(response, request)
		return
	}
	if err = request.ParseForm(); err != nil {
		http.Error(response, "Invalid form", http.StatusBadRequest)
		return
	}
	// Validate ownership even when the submitted thresholds are invalid.
	if err = s.store.CheckReminder(request.Context(), vehicle.ID, id); err != nil {
		s.notFound(response, err)
		return
	}
	window, err := reminder.ResolveSnooze(request.FormValue("preset"), request.FormValue("until_on"), request.FormValue("until_miles"), today, vehicle.LatestOdometer)
	if err != nil {
		message, ok := snoozeFormError(err)
		if !ok {
			s.fail(response, err)
			return
		}
		s.writeReminders(response, request, vehicle, today, message, id)
		return
	}
	if err = s.store.SetReminderSnooze(request.Context(), vehicle.ID, id, window.UntilOn, window.UntilMiles, now, today); err != nil {
		s.notFound(response, err)
		return
	}
	s.reminderChanged(response, request, vehicle, today)
}

func snoozeFormError(err error) (string, bool) {
	switch {
	case errors.Is(err, reminder.ErrSnoozeMileageUnknown):
		return "Set a current mileage before snoozing by miles.", true
	case errors.Is(err, reminder.ErrSnoozeDate):
		return "Choose a snooze date after today.", true
	case errors.Is(err, reminder.ErrSnoozeMiles):
		return "Snooze mileage must be a positive whole number.", true
	case errors.Is(err, reminder.ErrSnoozeMilesLow):
		return "Snooze mileage must be above the current reading.", true
	case errors.Is(err, reminder.ErrSnoozeEmpty):
		return "Choose a date or a mileage.", true
	case errors.Is(err, reminder.ErrSnoozePreset):
		return "Choose a snooze option.", true
	default:
		return "", false
	}
}

func (s *Server) deleteReminder(response http.ResponseWriter, request *http.Request) {
	today := s.today()
	vehicle, err := s.getVehicle(request, today)
	if err != nil {
		s.notFound(response, err)
		return
	}
	id, err := uuid.Parse(chi.URLParam(request, "reminderID"))
	if err != nil {
		http.NotFound(response, request)
		return
	}
	err = s.store.DeleteReminder(request.Context(), vehicle.ID, id)
	if errors.Is(err, repository.ErrNotFound) {
		http.NotFound(response, request)
		return
	}
	if err != nil {
		s.fail(response, err)
		return
	}
	s.reminderChanged(response, request, vehicle, today)
}

func (s *Server) reminderChanged(response http.ResponseWriter, request *http.Request, vehicle model.Vehicle, today time.Time) {
	if !isHTMX(request) {
		http.Redirect(response, request, "/vehicles/"+vehicle.ID.String()+"/reminders", http.StatusSeeOther)
		return
	}
	s.writeReminders(response, request, vehicle, today, "", uuid.Nil)
}

// HTMX posts replace only the list, including when a snooze form has an error.
func (s *Server) writeReminders(response http.ResponseWriter, request *http.Request, vehicle model.Vehicle, today time.Time, formError string, snoozeID uuid.UUID) {
	partial := request.Method == http.MethodPost && isHTMX(request)
	var data ui.PageData
	var err error
	if !partial {
		data, err = s.base(request, "Reminders")
		if err != nil {
			s.fail(response, err)
			return
		}
	}
	data.Vehicle = vehicle
	data.Error = formError
	if formError != "" && snoozeID == uuid.Nil {
		data.ReminderInput = request.PostForm
	}
	data.SnoozeReminderID = snoozeID
	data.Types, err = s.store.ListServiceTypes(request.Context())
	if err != nil {
		s.fail(response, err)
		return
	}
	rows, err := s.store.ListRemindersAsOf(request.Context(), &vehicle.ID, true, today)
	if err != nil {
		s.fail(response, err)
		return
	}
	data.Reminders, err = s.evaluateReminders(request.Context(), rows, today)
	if err != nil {
		s.fail(response, err)
		return
	}
	if partial {
		s.renderNamed(response, "reminders", "reminder-list", data)
		return
	}
	status := http.StatusOK
	if formError != "" {
		status = http.StatusBadRequest
	}
	s.render(response, status, "reminders", data)
}

// evaluateReminders evaluates reminders on today, projecting mileage intervals
// from each vehicle's recent mileage history.
func (s *Server) evaluateReminders(ctx context.Context, reminders []model.Reminder, today time.Time) ([]reminder.Result, error) {
	points, err := s.store.ListMileagePoints(ctx, reminder.ProjectionVehicles(reminders), reminder.ProjectionStart(today))
	if err != nil {
		return nil, err
	}
	return reminder.EvaluateAll(reminders, points, today), nil
}

func optionalPositiveInt(raw string) (*int, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(raw, 10, 32)
	if err != nil || n <= 0 {
		return nil, errors.New("positive")
	}
	return new(int(n)), nil
}

func optionalPositiveInt64(raw string) (*int64, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return nil, nil
	}
	n, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || n <= 0 {
		return nil, errors.New("positive")
	}
	return &n, nil
}
