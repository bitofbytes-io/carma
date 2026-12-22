package server

import (
	"net/http"

	"github.com/bitofbytes-io/carma/internal/middleware"
	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/go-chi/chi/v5"
	"github.com/google/uuid"
)

// Only an explicit switch changes Home. Following a receipt, alert or shared
// link must not silently change the preference on the driver's other devices.
func (s *Server) selectVehicle(w http.ResponseWriter, r *http.Request) {
	id, err := uuid.Parse(chi.URLParam(r, "vehicleID"))
	if err != nil {
		http.NotFound(w, r)
		return
	}
	if err = s.store.SelectVehicle(r.Context(), middleware.User(r).ID, id); err != nil {
		s.notFound(w, err)
		return
	}
	target := "/"
	base := "/vehicles/" + id.String()
	switch r.URL.Query().Get("section") {
	case "home":
		// The vehicle path also opens the chosen car on an older replica.
		target = base + "?view=home"
	case "schedule":
		target = base + "/reminders"
	case "records":
		target = base + "?view=records"
	case "costs":
		target = base + "?view=costs"
	case "warranty":
		target = base + "?view=warranty"
	case "forecast":
		target = base + "?view=forecast"
	}
	redirectAfterPost(w, r, target)
}

func (s *Server) householdCosts(w http.ResponseWriter, r *http.Request) {
	today := s.today()
	data, err := s.base(r, "All vehicle costs")
	if err != nil {
		s.fail(w, err)
		return
	}
	data.View = "costs"
	data.SpendYear = today.Year()
	data.VehicleSpending, err = s.store.HouseholdSpend(r.Context(), today)
	if err != nil {
		s.fail(w, err)
		return
	}
	for _, v := range data.VehicleSpending {
		data.Spend.YearToDateCents = model.AddCents(data.Spend.YearToDateCents, v.YearToDateCents)
		data.Spend.LifetimeCents = model.AddCents(data.Spend.LifetimeCents, v.LifetimeCents)
		data.Spend.PricedRecords += v.PricedRecords
	}
	s.render(w, http.StatusOK, "costs", data)
}
