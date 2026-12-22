package server

import (
	"errors"
	"net/http"
	"strings"

	"github.com/bitofbytes-io/carma/internal/metrics"
	"github.com/bitofbytes-io/carma/internal/middleware"
	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/repository"
	"github.com/bitofbytes-io/carma/internal/ui"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

func (s *Server) createRecord(response http.ResponseWriter, request *http.Request) {
	now, today := s.nowAndToday()
	vehicle, err := s.getVehicle(request, today)
	if err != nil {
		s.notFound(response, err)
		return
	}
	if err = s.parseMultipart(response, request, 16<<20); err != nil {
		s.multipartError(response, err)
		return
	}
	record, msg := recordFromForm(request)
	record.ID = uuid.New()
	record.VehicleID = vehicle.ID
	record.CreatedBy = middleware.User(request).ID
	record.CreatedAt = now
	record.UpdatedAt = record.CreatedAt
	if msg != "" {
		s.recordFormError(response, request, vehicle, record, false, msg)
		return
	}
	attachments, err := s.saveUploads(request, record.ID)
	if err != nil {
		if msg := s.rejectReceipts(response, request, attachments, err); msg != "" {
			s.recordFormError(response, request, vehicle, record, false, msg)
		}
		return
	}
	if _, err = s.store.CreateRecord(request.Context(), record, attachments, today); err != nil {
		s.countReceipts(metrics.ResultFailure, attachments)
		deferUploadCleanup(record.ID, attachments, err)
		s.fail(response, err)
		return
	}
	s.countReceipts(metrics.ResultSuccess, attachments)
	http.Redirect(response, request, "/records/"+record.ID.String(), http.StatusSeeOther)
}

func workPaymentConflict(response http.ResponseWriter) {
	http.Error(response, "This payment does not match the current work type. Reload the record and review the amount.", http.StatusConflict)
}

func (s *Server) updateRecord(response http.ResponseWriter, request *http.Request) {
	id, err := recordID(request)
	if err != nil {
		s.notFound(response, err)
		return
	}
	if err = request.ParseForm(); err != nil {
		http.Error(response, "Invalid form", 400)
		return
	}
	record, msg := recordFromForm(request)
	record.ID = id
	now, today := s.nowAndToday()
	record.UpdatedAt = now
	record.KeepWorkType = !request.PostForm.Has("work_type")
	record.KeepPlanPaid = !request.PostForm.Has("plan_paid")
	if msg == "" && !record.KeepWorkType && record.KeepPlanPaid {
		msg = "Review the plan payment before changing the work type."
	}
	if msg != "" {
		old, err := s.store.RecordByID(request.Context(), id)
		if err != nil {
			s.notFound(response, err)
			return
		}
		if record.KeepWorkType || record.KeepPlanPaid {
			record.WorkType = old.WorkType
		}
		// Apply the same protection as the database when redisplaying a
		// legacy form. Its warranty amount cannot prefill a package payment.
		legacyMaintenance := record.KeepWorkType && old.WorkType == model.WorkMaintenance
		if legacyMaintenance && strings.TrimSpace(request.PostFormValue("plan_paid")) != "" {
			workPaymentConflict(response)
			return
		}
		if record.KeepPlanPaid || legacyMaintenance {
			record.PlanPaidCents = old.PlanPaidCents
			record.MaintenancePaidCents = old.MaintenancePaidCents
		}
		record.VehicleID = old.VehicleID
		vehicle, err := s.store.GetVehicle(request.Context(), record.VehicleID, today)
		if err != nil {
			s.notFound(response, err)
			return
		}
		s.recordFormError(response, request, vehicle, record, true, msg)
		return
	}
	if err = s.store.UpdateRecord(request.Context(), record, today); err != nil {
		if errors.Is(err, repository.ErrWorkPayment) {
			workPaymentConflict(response)
			return
		}
		s.notFound(response, err)
		return
	}
	redirectAfterPost(response, request, "/records/"+id.String())
}

func (s *Server) record(response http.ResponseWriter, request *http.Request) {
	id, err := recordID(request)
	if err != nil {
		s.notFound(response, err)
		return
	}
	record, attachments, err := s.store.GetRecord(request.Context(), id)
	if err != nil {
		s.notFound(response, err)
		return
	}
	if isHTMX(request) && request.Header.Get("HX-Target") == "record-preview" {
		s.renderNamed(response, "record", "preview", ui.PageData{Record: record, Attachments: attachments})
		return
	}
	today := s.today()
	vehicle, err := s.store.GetVehicle(request.Context(), record.VehicleID, today)
	if err != nil {
		s.notFound(response, err)
		return
	}
	data, err := s.base(request, record.ServiceTypeName)
	if err != nil {
		s.fail(response, err)
		return
	}
	data.WarrantyActive = warrantyActive([]model.Record{record}, vehicle, today)
	data.Vehicle = vehicle
	data.Record = record
	data.Attachments = attachments
	s.render(response, 200, "record", data)
}

func (s *Server) deleteRecord(response http.ResponseWriter, request *http.Request) {
	id, err := recordID(request)
	if err != nil {
		s.notFound(response, err)
		return
	}
	vehicleID, keys, err := s.store.DeleteRecord(request.Context(), id, s.today())
	if err != nil {
		s.notFound(response, err)
		return
	}
	for _, key := range keys {
		s.deleteAsset(request, key)
	}
	redirectAfterPost(response, request, "/vehicles/"+vehicleID.String())
}

func (s *Server) createServiceType(response http.ResponseWriter, request *http.Request) {
	if err := request.ParseForm(); err != nil {
		http.Error(response, "Invalid form", 400)
		return
	}
	name := strings.TrimSpace(request.FormValue("name"))
	if name == "" || len(name) > 100 {
		http.Error(response, "Type name is required and must be under 100 characters", 400)
		return
	}
	_, err := s.store.CreateServiceType(request.Context(), model.ServiceType{ID: uuid.New(), Name: name, CreatedAt: s.now()})
	if errors.Is(err, repository.ErrConflict) {
		http.Error(response, "A service type with that name already exists", http.StatusConflict)
		return
	}
	if err != nil {
		s.fail(response, err)
		return
	}
	dest, _ := safeRedirectTarget(request.FormValue("return_to"))
	http.Redirect(response, request, dest, http.StatusSeeOther) //nolint:gosec // G710: dest is validated by safeRedirectTarget
}

func recordID(r *http.Request) (uuid.UUID, error) {
	id, err := uuid.Parse(chi.URLParam(r, "recordID"))
	if err != nil {
		return uuid.Nil, repository.ErrNotFound
	}
	return id, nil
}

func (s *Server) recordByID(r *http.Request) (model.Record, error) {
	id, err := recordID(r)
	if err != nil {
		return model.Record{}, err
	}
	return s.store.RecordByID(r.Context(), id)
}
