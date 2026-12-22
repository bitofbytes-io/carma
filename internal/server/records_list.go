package server

import (
	"net/http"
	"net/url"
	"strings"
	"time"

	carmaexport "github.com/bitofbytes-io/carma/internal/export"
	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/ui"
	"github.com/google/uuid"
)

func (s *Server) allRecords(response http.ResponseWriter, request *http.Request) {
	data, partial, err := s.recordsPage(request, "All records", "/records", nil)
	if err != nil {
		s.fail(response, err)
		return
	}
	if partial {
		s.renderNamed(response, "records", "records-section", data)
		return
	}
	s.render(response, 200, "records", data)
}

// Both routes swap just the records section for HTMX filter requests.
func (s *Server) recordsPage(request *http.Request, title, path string, id *uuid.UUID) (ui.PageData, bool, error) {
	partial := isHTMX(request)
	var data ui.PageData
	var err error
	if !partial {
		data, err = s.base(request, title)
		if err != nil {
			return data, false, err
		}
	}
	data.RecordsURL = path
	query := recordQuery(request, id)
	if id != nil {
		switch data.View {
		case "costs", "forecast", "warranty", "details":
			// These pages always use the complete history, even with stale filter parameters.
			query = model.RecordQuery{VehicleID: id, Desc: true}
		}
	}
	data.Params = cleanParams(request.URL.Query(), query)
	data.Records, err = s.store.ListRecords(request.Context(), query)
	if err != nil {
		return data, false, err
	}
	data.History = carmaexport.Summarize(data.Records)
	data.Types, err = s.store.ListServiceTypes(request.Context())
	return data, partial, err
}

func recordQuery(request *http.Request, vehicleID *uuid.UUID) model.RecordQuery {
	params := request.URL.Query()
	query := model.RecordQuery{
		VehicleID: vehicleID,
		Search:    strings.TrimSpace(params.Get("q")),
		Sort:      params.Get("sort"),
		Desc:      params.Get("direction") != "asc",
	}
	// The first sort option in the form is date, including links with
	// only a direction. Drop invalid fields from both the SQL and the UI.
	switch query.Sort {
	case "", "date":
		query.Sort = "date"
	case "cost", "mileage":
	default:
		query.Sort = "date"
		query.Desc = true
	}
	switch work := params.Get("work"); work {
	case model.WorkRepair, model.WorkMaintenance, model.WorkUnclassified:
		query.WorkType = work
	}
	if id, err := uuid.Parse(params.Get("type")); err == nil {
		query.ServiceTypeID = &id
	}
	if date, err := time.Parse("2006-01-02", params.Get("from")); err == nil {
		query.From = &date
	}
	if date, err := time.Parse("2006-01-02", params.Get("to")); err == nil {
		query.To = &date
	}
	return query
}

func cleanParams(in url.Values, q model.RecordQuery) url.Values {
	params := url.Values{}
	if q.WorkType != "" {
		params.Set("work", q.WorkType)
	}
	for _, key := range []string{"q", "type", "from", "to"} {
		if value := in.Get(key); value != "" {
			params.Set(key, value)
		}
	}
	if q.Sort != "date" || in.Get("sort") == "date" {
		params.Set("sort", q.Sort)
	}
	if !q.Desc {
		params.Set("direction", "asc")
	} else if in.Get("direction") == "desc" {
		params.Set("direction", "desc")
	}
	return params
}

// warrantyActive marks the records whose warranty still covers the vehicle
// today, judged at the vehicle's latest odometer. All records must belong to
// that vehicle.
func warrantyActive(records []model.Record, vehicle model.Vehicle, today time.Time) map[uuid.UUID]bool {
	active := map[uuid.UUID]bool{}
	for _, record := range records {
		if record.WarrantyActive(today, vehicle.LatestOdometer) {
			active[record.ID] = true
		}
	}
	return active
}
