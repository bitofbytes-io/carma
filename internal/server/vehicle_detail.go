package server

import (
	"net/http"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/ui"
	"github.com/google/uuid"
)

func (s *Server) vehicle(response http.ResponseWriter, request *http.Request) {
	vehicle, err := s.getVehicle(request)
	if err != nil {
		s.notFound(response, err)
		return
	}
	today := s.today()
	partial := isHTMX(request)
	var data ui.PageData
	if !partial {
		data, err = s.baseOn(request, vehicle.Nickname, today)
		if err != nil {
			s.fail(response, err)
			return
		}
	}
	data.Vehicle = vehicle
	data.RecordsURL = "/vehicles/" + vehicle.ID.String()
	data.Params = cleanParams(request.URL.Query())
	query := recordQuery(request, &vehicle.ID)
	data.Records, err = s.store.ListRecords(request.Context(), query)
	if err != nil {
		s.fail(response, err)
		return
	}
	data.Types, err = s.store.ListServiceTypes(request.Context())
	if err != nil {
		s.fail(response, err)
		return
	}
	data.WarrantyActive = s.warrantyActive(data.Records, vehicle)
	if partial {
		s.renderNamed(response, "vehicle", "records-section", data)
		return
	}
	reminders, err := s.store.ListRemindersAsOf(request.Context(), &vehicle.ID, false, today)
	if err != nil {
		s.fail(response, err)
		return
	}
	if data.Reminders, err = s.evaluateReminders(request.Context(), reminders, today); err != nil {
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
	}
	s.render(response, 200, "vehicle", data)
}
