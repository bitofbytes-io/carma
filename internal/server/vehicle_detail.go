package server

import (
	"net/http"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/reminder"
	"github.com/bitofbytes-io/carma/internal/ui"
	"github.com/google/uuid"
)

func (s *Server) vehicle(response http.ResponseWriter, request *http.Request) {
	if request.URL.Query().Get("view") == "home" {
		s.dashboard(response, request)
		return
	}
	today := s.today()
	vehicle, err := s.getVehicle(request, today)
	if err != nil {
		s.notFound(response, err)
		return
	}
	data, partial, err := s.recordsPage(request, vehicle.Nickname, "/vehicles/"+vehicle.ID.String(), &vehicle.ID)
	if err != nil {
		s.fail(response, err)
		return
	}
	data.Vehicle = vehicle
	data.Today = today
	switch data.View {
	case "records", "costs", "forecast", "details", "warranty":
	default:
		data.View = ""
		if len(data.Params) > 0 {
			data.View = "records"
		}
	}
	data.WarrantyActive = warrantyActive(data.Records, vehicle, today)
	if partial {
		s.renderNamed(response, "vehicle", "records-section", data)
		return
	}
	reminders, err := s.store.ListRemindersAsOf(request.Context(), &vehicle.ID, false, today)
	if err != nil {
		s.fail(response, err)
		return
	}
	recalls, err := s.store.ListRecalls(request.Context(), &vehicle.ID, true)
	if err != nil {
		s.fail(response, err)
		return
	}
	if data.RecallsCheckedAt, err = s.store.RecallCheckedAt(request.Context(), vehicle.ID); err != nil {
		s.fail(response, err)
		return
	}
	for _, recall := range recalls {
		if recall.DismissedAt == nil {
			data.Recalls = append(data.Recalls, recall)
		} else {
			data.DismissedRecalls = append(data.DismissedRecalls, recall)
		}
	}
	data.SpendYear = today.Year()
	data.Spend, err = s.store.VehicleSpend(request.Context(), vehicle.ID, today)
	if err != nil {
		s.fail(response, err)
		return
	}
	if data.Spend.PricedRecords > 0 {
		points, err := s.store.ListMileagePoints(request.Context(), []uuid.UUID{vehicle.ID}, time.Time{})
		if err != nil {
			s.fail(response, err)
			return
		}
		data.CostPerMile = model.ComputeCostPerMile(data.Spend, points, today)
		data.Reminders = reminder.EvaluateAll(reminders, points, today)
	} else if data.Reminders, err = s.evaluateReminders(request.Context(), reminders, today); err != nil {
		s.fail(response, err)
		return
	}
	if data.View == "warranty" || data.View == "costs" {
		data.Plans = []ui.PlanReport{
			{Name: "Extended warranty", Anchor: "plan", WorkType: model.WorkRepair, Payer: "Warranty", Plan: vehicle.Plan},
			{Name: "Maintenance package", Anchor: "maintenance", WorkType: model.WorkMaintenance, Payer: "Package", Plan: vehicle.Maintenance},
		}
		for i := range data.Plans {
			p := &data.Plans[i]
			p.Status = p.Plan.Status(today, vehicle.LatestOdometer)
			p.Summary = p.Plan.ComparePlan(p.WorkType, data.Records, today)
		}
		for _, r := range data.Records {
			if r.WorkType == "" {
				data.Unclassified++
			}
		}
	}
	if data.View == "forecast" {
		averages, err := s.store.ServiceCostAverages(request.Context(), []uuid.UUID{vehicle.ID}, today)
		if err != nil {
			s.fail(response, err)
			return
		}
		data.Forecast = reminder.BuildForecast(data.Reminders, averages, today)
	}
	s.render(response, 200, "vehicle", data)
}
