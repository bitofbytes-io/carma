package server

import (
	"context"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/reminder"
	"github.com/bitofbytes-io/carma/internal/ui"
	"github.com/google/uuid"
)

func (s *Server) vehicleFormError(response http.ResponseWriter, request *http.Request, vehicle model.Vehicle, editing bool, validation string) {
	data, err := s.base(request, "Vehicle")
	if err != nil {
		s.fail(response, err)
		return
	}
	data.Editing = editing
	data.Vehicle = vehicle
	data.Error = validation
	// Redisplay invalid limits and prices so a retry cannot silently clear them.
	data.InvalidPlanMiles = request.PostFormValue("plan_miles")
	data.InvalidMaintenanceMiles = request.PostFormValue("maintenance_miles")
	if vehicle.Plan.Price == nil {
		data.InvalidPlanPrice = request.PostFormValue("plan_price")
	}
	if vehicle.Maintenance.Price == nil {
		data.InvalidMaintenancePrice = request.PostFormValue("maintenance_price")
	}
	data.LegacyVehicleEdit = editing && !request.PostForm.Has("original_odometer")
	if vehicle.CurrentOdometer == nil {
		// An invalid optional reading must not silently become a request to
		// clear mileage on the next submit.
		data.InvalidVehicleMileage = strings.TrimSpace(request.PostFormValue("current_odometer"))
	}
	if !editing {
		data.ReminderPresets = ui.ReminderPresets(request.Form["reminder_preset"])
	}
	s.render(response, 400, "vehicle-form", data)
}

// presetReminders builds the starter reminders checked on the new-vehicle
// form. Like reminders added later, they start from the vehicle's creation
// date and mileage; when that mileage is unknown, mileage presets wait for the
// first reading. Unknown presets and missing service types are skipped.
func (s *Server) presetReminders(ctx context.Context, vehicle model.Vehicle, selected []string) ([]model.Reminder, error) {
	if len(selected) == 0 {
		return nil, nil
	}
	types, err := s.store.ListServiceTypes(ctx)
	if err != nil {
		return nil, err
	}
	var reminders []model.Reminder
	added := map[uuid.UUID]bool{}
	for _, name := range selected {
		preset, ok := reminder.FindPreset(name)
		if !ok {
			continue
		}
		for _, serviceType := range types {
			if !strings.EqualFold(serviceType.Name, preset.ServiceType) || added[serviceType.ID] {
				continue
			}
			added[serviceType.ID] = true
			var months *int
			var miles *int64
			if preset.Months > 0 {
				months = new(preset.Months)
			}
			if preset.Miles > 0 {
				miles = new(preset.Miles)
			}
			saved := newReminder(vehicle.ID, serviceType.ID, months, miles, vehicle.CreatedAt)
			saved.SetStartingMileage(vehicle.CurrentOdometer)
			reminders = append(reminders, saved)
		}
	}
	return reminders, nil
}

func vehicleFromForm(request *http.Request) (model.Vehicle, string) {
	vehicle := model.Vehicle{
		Nickname:     strings.TrimSpace(request.FormValue("nickname")),
		Make:         strings.TrimSpace(request.FormValue("make")),
		Model:        strings.TrimSpace(request.FormValue("model")),
		Trim:         strings.TrimSpace(request.FormValue("trim")),
		VIN:          strings.TrimSpace(request.FormValue("vin")),
		LicensePlate: strings.TrimSpace(request.FormValue("license_plate")),
		Notes:        strings.TrimSpace(request.FormValue("notes")),
	}
	msg := ""
	switch cover := request.FormValue("cover"); cover {
	case "", "forest", "desert", "coast", "photo":
		vehicle.Cover = cover
	default:
		msg = "Choose a cover from the list."
	}
	if vehicle.Nickname == "" {
		msg = "Nickname is required."
	}
	if raw := strings.TrimSpace(request.FormValue("year")); raw != "" {
		n, err := strconv.Atoi(raw)
		if err != nil || n < 1886 || n > 9999 {
			if msg == "" {
				msg = "Year is invalid."
			}
		} else {
			vehicle.Year = &n
		}
	}
	var err error
	if vehicle.CurrentOdometer, err = optionalMileage(request.FormValue("current_odometer")); err != nil && msg == "" {
		msg = "Current odometer must be a nonnegative whole number."
	}
	for _, item := range []struct {
		prefix, label string
		plan          *model.ExtendedPlan
	}{
		{"plan", "Extended warranty", &vehicle.Plan},
		{"maintenance", "Maintenance package", &vehicle.Maintenance},
	} {
		if raw := strings.TrimSpace(request.PostFormValue(item.prefix + "_price")); raw != "" {
			cents, err := model.ParseCents(raw)
			if err == nil {
				item.plan.Price = &cents
			} else if msg == "" {
				msg = item.label + " price must be a non-negative amount with at most two decimals."
			}
		}
		if item.plan.UntilMiles, err = planMileage(request.PostFormValue(item.prefix + "_miles")); err != nil && msg == "" {
			msg = item.label + " mileage limit must be a non-negative whole number."
		}
		for field, target := range map[string]**time.Time{"_start": &item.plan.Start, "_end": &item.plan.End} {
			if raw := request.PostFormValue(item.prefix + field); raw != "" {
				d, err := time.Parse(time.DateOnly, raw)
				if err == nil && d.Year() > 0 {
					*target = &d
				} else if msg == "" {
					msg = "Enter valid coverage dates for the " + strings.ToLower(item.label) + "."
				}
			}
		}
		if msg == "" && item.plan.Start != nil && item.plan.End != nil && item.plan.End.Before(*item.plan.Start) {
			msg = item.label + " coverage cannot end before it starts."
		}
	}
	return vehicle, msg
}

// Accept a plain odometer reading or conventional thousands separators.
// Misplaced commas can otherwise turn a decimal into a much larger limit.
func planMileage(raw string) (*int64, error) {
	raw = strings.TrimSpace(raw)
	miles, err := optionalMileage(raw)
	if err != nil || miles == nil {
		return nil, err
	}
	if strings.Contains(raw, ",") && raw != model.GroupDigits(*miles) {
		return nil, model.ErrInvalidOdometer
	}
	return miles, nil
}
