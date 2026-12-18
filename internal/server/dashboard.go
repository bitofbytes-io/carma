package server

import (
	"context"
	"net/http"
	"time"

	"github.com/bitofbytes-io/carma/internal/reminder"
	"github.com/bitofbytes-io/carma/internal/ui"
	"github.com/google/uuid"
)

func (s *Server) dashboard(response http.ResponseWriter, request *http.Request) {
	// The garage cards, attention list, and forecast share one household date.
	today := s.today()
	vehicles, err := s.store.ListVehicles(request.Context(), false, today)
	if err != nil {
		s.fail(response, err)
		return
	}
	// The garage lists the same active vehicles as the navigation.
	data := s.pageData(request, "Garage", vehicles)
	data.Vehicles = vehicles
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
	for _, result := range evaluated {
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
