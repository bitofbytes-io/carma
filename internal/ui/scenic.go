package ui

import (
	"cmp"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/reminder"
	"github.com/google/uuid"
)

// The same catalog drives automatic covers and the Add vehicle preview.
// Keys are year, normalized make, and normalized model. An E-Class decoded
// by vPIC carries the model number in its trim.
var scenicCatalog = map[string]string{
	"2027/mercedes/e450":           "e450",
	"2027/mercedesbenz/e450":       "e450",
	"2027/mercedes/e4504matic":     "e450",
	"2027/mercedesbenz/e4504matic": "e450",
	"2026/ford/ranger":             "ranger",
	"2019/subaru/outback":          "outback",
	"2021/toyota/tacoma":           "tacoma",
	"2023/porsche/911":             "911",
	"2023/porsche/911carrera":      "911",
}

func modelCover(v model.Vehicle) string {
	if v.Year == nil {
		return ""
	}
	normalize := func(s string) string { return strings.NewReplacer("-", "", " ", "").Replace(strings.ToLower(s)) }
	name := normalize(v.Model)
	if name == "eclass" && strings.HasPrefix(normalize(v.Trim), "e450") {
		name = "e450"
	}
	return scenicCatalog[strconv.Itoa(*v.Year)+"/"+normalize(v.Make)+"/"+name]
}

func coverURL(v model.Vehicle, asset func(string) string) string {
	scene := modelCover(v)
	switch v.Cover {
	case "forest", "desert", "coast":
		scene = v.Cover
	case "photo":
		scene = ""
	}
	if scene == "" {
		if v.PhotoKey != "" {
			return "/vehicles/" + v.ID.String() + "/photo"
		}
		scene = "forest"
	}
	return asset("scenic/" + scene + ".webp")
}

func serviceIcon(name string) string {
	name = strings.ToLower(name)
	switch {
	case strings.Contains(name, "oil"):
		return "oil"
	case strings.Contains(name, "tire"), strings.Contains(name, "wheel"):
		return "tire"
	case strings.Contains(name, "fluid"), strings.Contains(name, "coolant"):
		return "drop"
	case strings.Contains(name, "brake"):
		return "brakes"
	case strings.Contains(name, "inspection"):
		return "records"
	default:
		return "fix"
	}
}

func (d PageData) HasVehicle() bool { return d.Vehicle.ID != uuid.Nil }

// SelectedVehicle only considers active vehicles. A missing or archived
// preference falls back to the first nickname in the navigation.
func (d PageData) SelectedVehicle() model.Vehicle {
	if d.User != nil && d.User.LastVehicleID != nil {
		for _, v := range d.NavVehicles {
			if v.ID == *d.User.LastVehicleID {
				return v
			}
		}
	}
	if len(d.NavVehicles) > 0 {
		return d.NavVehicles[0]
	}
	return model.Vehicle{}
}

func (d PageData) Home() bool {
	return d.HasVehicle() && (d.Page == "dashboard" || d.Page == "vehicle") && d.View == ""
}

func (d PageData) Section() string {
	switch d.Page {
	case "record", "records", "record-form", "history", "history-print":
		return "records"
	case "costs":
		return "costs"
	case "reminders":
		return "schedule"
	case "vehicle":
		switch d.View {
		case "records":
			return "records"
		case "costs", "forecast", "warranty":
			return "costs"
		}
	}
	return "home"
}

func (d PageData) Heading() string {
	switch d.Page {
	case "vehicle":
		switch d.View {
		case "records":
			return "Service history"
		case "costs", "forecast", "warranty":
			return "Costs"
		case "details":
			return "Vehicle details"
		}
	case "vehicle-form":
		if d.Editing {
			return "Edit vehicle"
		}
		return "Add vehicle"
	case "record-form":
		if d.Editing {
			return "Edit record"
		}
		return "Log service"
	case "reminders":
		return "Schedule"
	}
	if d.Home() {
		return d.Vehicle.Nickname
	}
	return d.Title
}

func (d PageData) Alerts() int {
	count := len(d.RecallAlerts) + len(d.Attention)
	if d.Page == "vehicle" {
		count = len(d.Recalls)
		for _, r := range d.Reminders {
			if r.Status == reminder.Soon || r.Status == reminder.Due {
				count++
			}
		}
	}
	return count
}

// Upcoming keeps the settings table in service order but surfaces urgent
// work first. An undated reminder sorts after a known date of equal urgency.
func (d PageData) Upcoming() []reminder.Result {
	var active []reminder.Result
	for _, r := range d.Reminders {
		if r.Status != reminder.Disabled && r.Status != reminder.Snoozed {
			active = append(active, r)
		}
	}
	rank := map[reminder.Status]int{reminder.Due: 0, reminder.Soon: 1, reminder.OK: 2}
	date := func(r reminder.Result) time.Time {
		t := time.Date(9999, 12, 31, 0, 0, 0, 0, time.UTC)
		if r.DueDate != nil {
			t = *r.DueDate
		}
		if r.ProjectedDueDate != nil && r.ProjectedDueDate.Before(t) {
			t = *r.ProjectedDueDate
		}
		return t
	}
	slices.SortStableFunc(active, func(a, b reminder.Result) int {
		if n := cmp.Compare(rank[a.Status], rank[b.Status]); n != 0 {
			return n
		}
		return date(a).Compare(date(b))
	})
	return active
}

func (d PageData) Recent() []model.Record {
	var recent []model.Record
	for _, r := range d.Records {
		if !d.Today.IsZero() && r.OccurredOn.Format(time.DateOnly) > d.Today.Format(time.DateOnly) {
			continue
		}
		recent = append(recent, r)
		if len(recent) == 3 {
			break
		}
	}
	return recent
}

type MonthlySpend struct {
	Name        string
	Cents, Peak int64
}

func (d PageData) Monthly() [12]MonthlySpend {
	var months [12]MonthlySpend
	var peak int64
	for _, r := range d.Records {
		if r.CostCents == nil || r.OccurredOn.Year() != d.SpendYear || r.OccurredOn.Format(time.DateOnly) > d.Today.Format(time.DateOnly) {
			continue
		}
		m := &months[r.OccurredOn.Month()-1]
		m.Cents = model.AddCents(m.Cents, *r.CostCents)
		peak = max(peak, m.Cents)
	}
	for i := range months {
		months[i].Name = time.Month(i + 1).String()[:3]
		months[i].Peak = max(1, peak)
	}
	return months
}
