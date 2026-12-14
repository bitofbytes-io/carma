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
	vehicle, err := s.getVehicle(request)
	if err != nil {
		s.notFound(response, err)
		return
	}
	s.writeReminders(response, request, vehicle, "", uuid.Nil)
}

func (s *Server) upsertReminder(response http.ResponseWriter, request *http.Request) {
	vehicle, err := s.getVehicle(request)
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
		http.Error(response, "Service type is required", 400)
		return
	}
	months, monthsErr := optionalPositiveInt(request.FormValue("months"))
	miles, milesErr := optionalPositiveInt64(request.FormValue("miles"))
	if monthsErr != nil || milesErr != nil || (months == nil && miles == nil) {
		http.Error(response, "Set a positive month or mileage interval", 400)
		return
	}
	now := s.now()
	savedReminder := model.Reminder{
		ID:             uuid.New(),
		VehicleID:      vehicle.ID,
		ServiceTypeID:  serviceTypeID,
		IntervalMonths: months,
		IntervalMiles:  miles,
		// LatestOdometer excludes readings and service records dated after today.
		StartingOdometer: vehicle.LatestOdometer,
		// With no mileage reached yet, the first valid check-in becomes the
		// baseline of a mileage reminder.
		StartingOdometerPending: miles != nil && vehicle.LatestOdometer == nil,
		Enabled:                 request.FormValue("enabled") == "true",
		CreatedAt:               now,
		UpdatedAt:               now,
	}
	if _, err = s.store.UpsertReminder(request.Context(), savedReminder); err != nil {
		s.fail(response, err)
		return
	}
	s.reminderChanged(response, request, vehicle)
}

func (s *Server) snoozeReminder(response http.ResponseWriter, request *http.Request) {
	vehicle, err := s.getVehicle(request)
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
	// A mileage snooze counts from today's mileage, the same reading the
	// reminder is evaluated against, not from a record dated later.
	today := s.today()
	rows, err := s.store.ListRemindersAsOf(request.Context(), &vehicle.ID, true, today)
	if err != nil {
		s.fail(response, err)
		return
	}
	var current *model.Reminder
	for i := range rows {
		if rows[i].ID == id {
			current = &rows[i]
			break
		}
	}
	if current == nil {
		http.NotFound(response, request)
		return
	}
	window, err := reminder.ResolveSnooze(request.FormValue("preset"), request.FormValue("until_on"), request.FormValue("until_miles"), today, current.LatestOdometer)
	if err != nil {
		message, ok := snoozeFormError(err)
		if !ok {
			s.fail(response, err)
			return
		}
		s.writeReminders(response, request, vehicle, message, id)
		return
	}
	if err = s.store.SetReminderSnooze(request.Context(), vehicle.ID, id, window.UntilOn, window.UntilMiles, s.now(), today); err != nil {
		s.notFound(response, err)
		return
	}
	s.reminderChanged(response, request, vehicle)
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
	vehicle, err := s.getVehicle(request)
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
	s.reminderChanged(response, request, vehicle)
}

func (s *Server) reminderChanged(response http.ResponseWriter, request *http.Request, vehicle model.Vehicle) {
	if !isHTMX(request) {
		http.Redirect(response, request, "/vehicles/"+vehicle.ID.String()+"/reminders", http.StatusSeeOther)
		return
	}
	s.writeReminders(response, request, vehicle, "", uuid.Nil)
}

// HTMX posts replace only the list, including when a snooze form has an error.
func (s *Server) writeReminders(response http.ResponseWriter, request *http.Request, vehicle model.Vehicle, formError string, snoozeID uuid.UUID) {
	partial := request.Method == http.MethodPost && isHTMX(request)
	today := s.today()
	var data ui.PageData
	var err error
	if !partial {
		data, err = s.baseOn(request, "Reminders", today)
		if err != nil {
			s.fail(response, err)
			return
		}
	}
	data.Vehicle = vehicle
	data.Error = formError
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
	points, err := s.store.ListMileagePoints(ctx, reminder.ProjectionVehicles(reminders), today.AddDate(0, -reminder.EstimateWindowMonths, 0))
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
	n, err := strconv.Atoi(raw)
	if err != nil || n <= 0 {
		return nil, errors.New("positive")
	}
	return &n, nil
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
