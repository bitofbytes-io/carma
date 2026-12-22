package server

import (
	"context"
	"log/slog"
	"net/http"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/reminder"
	"github.com/bitofbytes-io/carma/internal/ui"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func (s *Server) dashboard(response http.ResponseWriter, request *http.Request) {
	// The selected vehicle, attention list, and forecast share one household date.
	today := s.today()
	vehicles, err := s.store.ListVehicles(request.Context(), false, today)
	if err != nil {
		s.fail(response, err)
		return
	}
	data := s.pageData(request, "Home", vehicles)
	data.View = ""
	data.Vehicle = data.SelectedVehicle()
	// The switch redirect carries the selected ID through a mixed rollout.
	// A stale bookmark for an archived vehicle goes back to the active fallback.
	if raw := chi.URLParam(request, "vehicleID"); raw != "" {
		id, err := uuid.Parse(raw)
		if err != nil {
			http.NotFound(response, request)
			return
		}
		for _, v := range vehicles {
			if v.ID == id {
				data.Vehicle = v
				break
			}
		}
		if data.Vehicle.ID != id || id == uuid.Nil {
			http.Redirect(response, request, "/", http.StatusSeeOther)
			return
		}
	}
	if data.HasVehicle() {
		s.trySpotlight(request.Context(), &data, today)
	}
	if err = s.loadAttention(request.Context(), &data, today); err != nil {
		s.fail(response, err)
		return
	}
	s.render(response, http.StatusOK, "dashboard", data)
}

// loadAttention fills the dashboard's "Needs attention" lists (overdue and
// due-soon reminders, and vehicles with open recalls) and its 12-month forecast.
// today is the household date used for reminder inputs, evaluation, and costs,
// so a request that crosses midnight still uses one date.
func (s *Server) loadAttention(ctx context.Context, data *ui.PageData, today time.Time) error {
	reminders, err := s.store.ListRemindersAsOf(ctx, nil, false, today)
	if err != nil {
		return err
	}
	evaluated, err := s.evaluateReminders(ctx, reminders, today)
	if err != nil {
		return err
	}
	data.Attention = nil
	data.Reminders = nil
	for _, result := range evaluated {
		if result.Reminder.VehicleID == data.Vehicle.ID {
			data.Reminders = append(data.Reminders, result)
		}
		if result.Status == reminder.Due || result.Status == reminder.Soon {
			data.Attention = append(data.Attention, result)
		}
	}
	vehicleIDs := make([]uuid.UUID, 0, len(reminders))
	seen := map[uuid.UUID]bool{}
	for _, schedule := range reminders {
		if !seen[schedule.VehicleID] {
			seen[schedule.VehicleID] = true
			vehicleIDs = append(vehicleIDs, schedule.VehicleID)
		}
	}
	averages, err := s.store.ServiceCostAverages(ctx, vehicleIDs, today)
	if err != nil {
		return err
	}
	data.Forecast = reminder.BuildForecast(evaluated, averages, today)
	recalls, err := s.store.ListRecalls(ctx, nil, false)
	if err != nil {
		return err
	}
	data.RecallAlerts = ui.GroupRecalls(recalls)
	return nil
}

// The optional summary must not hide garage alerts or fail an already saved check-in.
func (s *Server) trySpotlight(ctx context.Context, data *ui.PageData, today time.Time) {
	if err := s.loadSpotlight(ctx, data, today); err != nil {
		slog.Warn("vehicle summary unavailable", "error", err)
		data.SpotlightUnavailable = true
	}
}

// loadSpotlight only fetches the three most recent services on the garage.
func (s *Server) loadSpotlight(ctx context.Context, data *ui.PageData, today time.Time) error {
	data.Today = today
	data.SpendYear = today.Year()
	id := data.Vehicle.ID
	var err error
	data.Records, err = s.store.ListRecords(ctx, model.RecordQuery{VehicleID: &id, To: &today, Desc: true, Limit: 3})
	if err != nil {
		return err
	}
	data.Spend, err = s.store.VehicleSpend(ctx, id, today)
	if err != nil || data.Spend.PricedRecords == 0 {
		return err
	}
	points, err := s.store.ListMileagePoints(ctx, []uuid.UUID{id}, time.Time{})
	if err != nil {
		return err
	}
	data.CostPerMile = model.ComputeCostPerMile(data.Spend, points, today)
	return nil
}
