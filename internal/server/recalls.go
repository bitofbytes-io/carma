package server

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/http"
	"strconv"
	"strings"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/nhtsa"
	"github.com/bitofbytes-io/carma/internal/reminder"
	"github.com/bitofbytes-io/carma/internal/ui"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// VINDecoder looks up a vehicle's make, model, and year from its VIN.
type VINDecoder interface {
	DecodeVIN(ctx context.Context, vin string) (nhtsa.Vehicle, error)
}

// EnableVINDecode adds the "Decode VIN" button to the vehicle form.
func (s *Server) EnableVINDecode(decoder VINDecoder) {
	s.vinDecoder = decoder
}

// recallCheckTimeout bounds one background recall check, which makes several
// NHTSA requests.
const recallCheckTimeout = 2 * time.Minute

// RecallChecker checks one vehicle's NHTSA recalls and saves the result.
type RecallChecker interface {
	CheckVehicle(ctx context.Context, vehicle model.Vehicle) error
}

// EnableRecallCheck checks a vehicle's recalls as soon as it is added or
// edited, instead of waiting for the next scheduled check.
func (s *Server) EnableRecallCheck(checker RecallChecker) {
	s.recallChecker = checker
}

// checkRecallsSoon starts a recall check for a saved vehicle in the
// background. The request does not wait for it, and a failure is only logged:
// the scheduled check retries the vehicle.
func (s *Server) checkRecallsSoon(vehicle model.Vehicle) {
	if s.recallChecker == nil || vehicle.ArchivedAt != nil {
		return
	}
	s.recallMu.Lock()
	defer s.recallMu.Unlock()
	if s.recallsClosed {
		return
	}
	s.recallChecks.Go(func() {
		ctx, cancel := context.WithTimeout(s.recallCtx, recallCheckTimeout)
		defer cancel()
		if err := s.recallChecker.CheckVehicle(ctx, vehicle); err != nil {
			slog.Warn("recall check after save failed", "vehicle_id", vehicle.ID, "error", err)
		}
	})
}

// CloseRecallChecks stops vehicle saves from starting recall checks; the
// scheduled check covers the vehicles saved afterwards. Call it before
// shutting the HTTP server down, so that a handler still running at the
// shutdown deadline cannot start a check DrainRecallChecks does not wait for.
func (s *Server) CloseRecallChecks() {
	s.recallMu.Lock()
	s.recallsClosed = true
	s.recallMu.Unlock()
}

// DrainRecallChecks waits for the background recall checks started by vehicle
// saves, canceling them if ctx ends first. Call it after CloseRecallChecks and
// the HTTP server's shutdown, and before the store closes.
func (s *Server) DrainRecallChecks(ctx context.Context) {
	done := make(chan struct{})
	go func() {
		s.recallChecks.Wait()
		close(done)
	}()
	select {
	case <-done:
	case <-ctx.Done():
		s.cancelRecallChecks()
		<-done
	}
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

// decodeVIN answers the vehicle form's "Decode VIN" button with the identity
// fields filled in from NHTSA, keeping what was typed when decoding fails.
func (s *Server) decodeVIN(response http.ResponseWriter, request *http.Request) {
	if s.vinDecoder == nil {
		http.Error(response, "Not found", http.StatusNotFound)
		return
	}
	request.Body = http.MaxBytesReader(response, request.Body, 64<<10)
	if err := request.ParseForm(); err != nil {
		http.Error(response, "Invalid form", http.StatusBadRequest)
		return
	}
	data := ui.PageData{VINDecode: true}
	data.Vehicle.VIN = strings.TrimSpace(request.PostFormValue("vin"))
	data.Vehicle.Make = strings.TrimSpace(request.PostFormValue("make"))
	data.Vehicle.Model = strings.TrimSpace(request.PostFormValue("model"))
	data.Vehicle.Trim = strings.TrimSpace(request.PostFormValue("trim"))
	data.Vehicle.LicensePlate = strings.TrimSpace(request.PostFormValue("license_plate"))
	if year, err := strconv.Atoi(strings.TrimSpace(request.PostFormValue("year"))); err == nil {
		data.Vehicle.Year = &year
	}
	decoded, err := s.vinDecoder.DecodeVIN(request.Context(), data.Vehicle.VIN)
	switch {
	case errors.Is(err, nhtsa.ErrInvalidVIN), errors.Is(err, nhtsa.ErrNotDecoded):
		data.VINError = true
		data.VINMessage = err.Error() + "."
	case err != nil:
		slog.Warn("VIN decode failed", "error", err)
		data.VINError = true
		data.VINMessage = "NHTSA's VIN lookup is not responding. Try again later or enter the details yourself."
	default:
		data.Vehicle.VIN = nhtsa.NormalizeVIN(data.Vehicle.VIN)
		data.Vehicle.Make, data.Vehicle.Model = decoded.Make, decoded.Model
		data.Vehicle.Trim = decoded.Trim
		if decoded.Year != nil {
			data.Vehicle.Year = decoded.Year
		}
		data.VINMessage = strings.TrimSpace(fmt.Sprintf("Filled in from NHTSA: %s %s %s.", yearText(decoded.Year), decoded.Make, decoded.Model))
		if decoded.Warning != "" {
			data.VINMessage += " NHTSA noted: " + decoded.Warning
		}
	}
	s.renderNamed(response, "vehicle-form", "vehicle-identity", data)
}

func yearText(year *int) string {
	if year == nil {
		return ""
	}
	return strconv.Itoa(*year)
}

func (s *Server) dismissRecall(response http.ResponseWriter, request *http.Request) {
	now := s.now().UTC()
	s.setRecallDismissed(response, request, &now)
}

func (s *Server) restoreRecall(response http.ResponseWriter, request *http.Request) {
	s.setRecallDismissed(response, request, nil)
}

func (s *Server) setRecallDismissed(response http.ResponseWriter, request *http.Request, dismissedAt *time.Time) {
	vehicle, err := s.getVehicle(request)
	if err != nil {
		s.notFound(response, err)
		return
	}
	if err = s.store.SetRecallDismissed(request.Context(), vehicle.ID, chi.URLParam(request, "campaign"), dismissedAt); err != nil {
		s.notFound(response, err)
		return
	}
	redirectAfterPost(response, request, "/vehicles/"+vehicle.ID.String()+"#recalls")
}
