package server

import (
	"net/http"
	"strings"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/repository"
	"github.com/bitofbytes-io/carma/internal/ui"
	"github.com/google/uuid"
)

func (s *Server) newRecord(response http.ResponseWriter, request *http.Request) {
	today := s.today()
	vehicle, err := s.getVehicle(request, today)
	if err != nil {
		s.notFound(response, err)
		return
	}
	record, logAgainFrom, err := s.draftRecord(request, vehicle, today)
	if err != nil {
		s.notFound(response, err)
		return
	}
	data, err := s.recordFormData(request, vehicle, record, false)
	if err != nil {
		s.fail(response, err)
		return
	}
	data.LogAgainFrom = logAgainFrom
	s.render(response, http.StatusOK, "record-form", data)
}

// draftRecord is the unsaved new-record form. A schedule link can select a service
// type. With from, service type, vendor, cost, and notes are copied from
// that vehicle's record; the date stays today and the odometer is the latest
// mileage the vehicle page shows. Receipts are not copied, and the source row
// is only read.
func (s *Server) draftRecord(request *http.Request, vehicle model.Vehicle, today time.Time) (model.Record, string, error) {
	draft := model.Record{OccurredOn: today}
	if strings.TrimSpace(request.URL.Query().Get("from")) == "" {
		if id, err := uuid.Parse(request.URL.Query().Get("type")); err == nil {
			draft.ServiceTypeID = id
			draft.WorkType = model.WorkMaintenance
		}
		if work := request.URL.Query().Get("work"); work == model.WorkRepair || work == model.WorkMaintenance {
			draft.WorkType = work
		}
		return draft, "", nil
	}
	source, err := s.repeatSource(request, vehicle.ID)
	if err != nil {
		return model.Record{}, "", err
	}
	draft.ServiceTypeID = source.ServiceTypeID
	draft.WorkType = source.WorkType
	draft.Vendor = source.Vendor
	draft.Notes = source.Notes
	draft.CostCents = copyInt64(source.CostCents)
	draft.OdometerMiles = copyInt64(vehicle.LatestOdometer)
	return draft, source.ID.String(), nil
}

// repeatSource loads the record named by from when it belongs to vehicleID.
func (s *Server) repeatSource(request *http.Request, vehicleID uuid.UUID) (model.Record, error) {
	id, err := uuid.Parse(strings.TrimSpace(request.URL.Query().Get("from")))
	if err != nil {
		return model.Record{}, repository.ErrNotFound
	}
	source, err := s.store.RecordByID(request.Context(), id)
	if err != nil {
		return model.Record{}, err
	}
	if source.VehicleID != vehicleID {
		return model.Record{}, repository.ErrNotFound
	}
	return source, nil
}

func copyInt64(value *int64) *int64 {
	if value == nil {
		return nil
	}
	copied := *value
	return &copied
}

func (s *Server) editRecord(response http.ResponseWriter, request *http.Request) {
	record, err := s.recordByID(request)
	if err != nil {
		s.notFound(response, err)
		return
	}
	vehicle, err := s.store.GetVehicle(request.Context(), record.VehicleID, s.today())
	if err != nil {
		s.notFound(response, err)
		return
	}
	data, err := s.recordFormData(request, vehicle, record, true)
	if err != nil {
		s.fail(response, err)
		return
	}
	s.render(response, 200, "record-form", data)
}

func (s *Server) recordFormData(request *http.Request, vehicle model.Vehicle, record model.Record, editing bool) (ui.PageData, error) {
	data, err := s.base(request, "Record")
	if err != nil {
		return data, err
	}
	data.Vehicle = vehicle
	data.Record = record
	data.Editing = editing
	data.Types, err = s.store.ListServiceTypes(request.Context())
	if err != nil {
		return data, err
	}
	data.Vendors, err = s.store.ListVendors(request.Context())
	return data, err
}

func optionalMileage(raw string) (*int64, error) {
	if strings.TrimSpace(raw) == "" {
		return nil, nil
	}
	miles, err := model.ParseOdometerMiles(strings.ReplaceAll(raw, ",", ""))
	if err != nil {
		return nil, err
	}
	return &miles, nil
}

func recordFromForm(request *http.Request) (model.Record, string) {
	record := model.Record{Vendor: strings.TrimSpace(request.FormValue("vendor")), Notes: strings.TrimSpace(request.FormValue("notes"))}
	var msg string
	invalid := func(message string) {
		if msg == "" {
			msg = message
		}
	}
	var err error
	if record.OccurredOn, err = time.Parse(time.DateOnly, request.FormValue("occurred_on")); err != nil {
		invalid("Date is required.")
	}
	if record.ServiceTypeID, err = uuid.Parse(request.FormValue("service_type_id")); err != nil {
		invalid("Service type is required.")
	}
	if record.OdometerMiles, err = optionalMileage(request.FormValue("odometer")); err != nil {
		invalid("Odometer must be a non-negative whole number.")
	}
	if raw := strings.TrimSpace(request.FormValue("cost")); raw != "" {
		cents, err := model.ParseCents(raw)
		if err != nil {
			invalid("Cost must be a non-negative amount with at most two decimals.")
		} else {
			record.CostCents = &cents
		}
	}
	record.WorkType = request.PostFormValue("work_type")
	switch record.WorkType {
	case model.WorkMaintenance, model.WorkRepair:
	case "":
		if strings.HasPrefix(request.URL.Path, "/coverage/") || request.PostForm.Has("work_type") {
			invalid("Choose Maintenance or Repair.")
		}
	default:
		invalid("Choose Maintenance or Repair.")
	}
	if raw := strings.TrimSpace(request.PostFormValue("plan_paid")); raw != "" {
		cents, err := model.ParseCents(raw)
		if err != nil {
			invalid("Plan payment must be a non-negative amount with at most two decimals.")
		} else if record.WorkType == model.WorkMaintenance {
			record.MaintenancePaidCents = &cents
		} else {
			record.PlanPaidCents = &cents
		}
	}
	if raw := strings.TrimSpace(request.FormValue("warranty_until")); raw != "" {
		date, err := time.Parse(time.DateOnly, raw)
		if err != nil {
			invalid("Warranty end date must be a valid date.")
		} else {
			record.WarrantyUntilOn = &date
			if !record.OccurredOn.IsZero() && model.ValidateWarranty(record.OccurredOn, &date) != nil {
				invalid("Warranty end date cannot be before the service date.")
			}
		}
	}
	if record.WarrantyUntilMiles, err = optionalMileage(request.FormValue("warranty_miles")); err != nil {
		invalid("Warranty mileage must be a non-negative whole number.")
	}
	return record, msg
}

func (s *Server) recordFormError(response http.ResponseWriter, request *http.Request, vehicle model.Vehicle, record model.Record, editing bool, msg string) {
	data, err := s.recordFormData(request, vehicle, record, editing)
	if err != nil {
		s.fail(response, err)
		return
	}
	if !editing && strings.TrimSpace(request.URL.Query().Get("from")) != "" {
		if source, err := s.repeatSource(request, vehicle.ID); err == nil {
			data.LogAgainFrom = source.ID.String()
		}
	}
	if record.CoveredAmount() == nil {
		data.InvalidPayment = request.PostFormValue("plan_paid")
	}
	data.Error = msg
	s.render(response, 400, "record-form", data)
}
