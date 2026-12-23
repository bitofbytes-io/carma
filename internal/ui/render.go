package ui

import (
	"embed"
	"fmt"
	"html/template"
	"io"
	"net/url"
	"strings"
	"time"

	carmaexport "github.com/bitofbytes-io/carma/internal/export"
	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/nhtsa"
	"github.com/bitofbytes-io/carma/internal/reminder"
	"github.com/google/uuid"
)

//go:embed templates/*.html
var files embed.FS

type Renderer struct{ pages map[string]*template.Template }

type PlanReport struct {
	Name, Anchor, WorkType, Payer string
	Plan                          model.ExtendedPlan
	Summary                       model.PlanSummary
	Status                        model.PlanStatus
}

// PageData supplies the base layout and the fields used by each page.
type PageData struct {
	VehicleSpending                     []model.VehicleSpend
	SpotlightUnavailable                bool
	Plans                               []PlanReport
	Unclassified                        int
	Page, View                          string
	Today                               time.Time
	Title, Error, Redirect, RecordsURL  string
	MaxUploadBytes                      int64
	Authenticated, Development, Editing bool
	User                                *model.User
	NavVehicles, Vehicles               []model.Vehicle
	Vehicle                             model.Vehicle
	Record                              model.Record
	Records                             []model.Record
	Types                               []model.ServiceType
	// Vendors are distinct shops already used in the household, most recent
	// first, suggested on the record form.
	Vendors              []string
	Attachments          []model.Attachment
	Reminders, Attention []reminder.Result
	// SnoozeReminderID is the reminder whose snooze form failed, so that panel
	// stays open beside Error.
	SnoozeReminderID                                          uuid.UUID
	ReminderInput                                             url.Values
	InvalidVehicleMileage                                     string
	InvalidPlanPrice, InvalidMaintenancePrice, InvalidPayment string
	InvalidPlanMiles, InvalidMaintenanceMiles                 string
	LegacyVehicleEdit                                         bool
	Params                                                    url.Values
	OdometerForm                                              OdometerForm
	ReminderPresets                                           []ReminderPreset
	// Forecast is the dashboard's expected services over the next 12 months.
	Forecast reminder.Forecast
	// Recalls are the vehicle page's NHTSA campaigns, open and dismissed.
	Recalls, DismissedRecalls []model.Recall
	// RecallsCheckedAt is when the vehicle's recalls were last checked, or nil
	// if they never were.
	RecallsCheckedAt *time.Time
	// RecallAlerts are the dashboard's vehicles with open recalls.
	RecallAlerts []RecallAlert
	// VINDecode shows the vehicle form's "Decode VIN" button; VINMessage is
	// the outcome of a decode.
	VINDecode  bool
	VINMessage string
	VINError   bool
	// History totals the printable history's records, dated Generated.
	// HideCosts drops prices from the buyer print view when costs=hidden.
	History   carmaexport.HistorySummary
	Generated time.Time
	HideCosts bool
	// Spend is the vehicle page's cost summary for SpendYear and all time.
	Spend     model.SpendSummary
	SpendYear int
	// CostPerMile relates Spend to the odometer. Its figures are nil when the
	// vehicle has no two mileage points to measure by.
	CostPerMile model.CostPerMileSummary
	// WarrantyActive holds the IDs of the listed records whose warranty still
	// covers the vehicle. Only pages that know one vehicle set it.
	WarrantyActive map[uuid.UUID]bool
	// LogAgainFrom is the source record when the new-record form was opened
	// from Log again. Empty on a blank form and when editing.
	LogAgainFrom string
}

// OdometerForm is the quick mileage update control for one vehicle. Return is
// the page showing it: "dashboard" or "vehicle".
type OdometerForm struct {
	Vehicle      model.Vehicle
	Return       string
	Value, Error string
	Confirm      bool
}

// ReminderPreset is a starter reminder checkbox on the new-vehicle form.
type ReminderPreset struct {
	reminder.Preset
	Checked bool
}

// ReminderPresets lists every preset, checking those named in selected.
func ReminderPresets(selected []string) []ReminderPreset {
	options := make([]ReminderPreset, 0, len(reminder.Presets))
	for _, preset := range reminder.Presets {
		option := ReminderPreset{Preset: preset}
		for _, name := range selected {
			if found, ok := reminder.FindPreset(name); ok && found.ServiceType == preset.ServiceType {
				option.Checked = true
			}
		}
		options = append(options, option)
	}
	return options
}

// Dollars formats cents exactly as dollars, such as "$1234.50" or "-$0.05".
func Dollars(cents int64) string {
	return model.FormatCents(cents, "$")
}

// PerMile formats a cost per mile as dollars to the cent, such as "$0.42".
func PerMile(c *model.CostPerMile) string {
	return fmt.Sprintf("$%.2f", c.PerMileCents()/100)
}

// NewWithAssets renders pages that link each static file, such as
// "styles.css", at assetURL(name).
func NewWithAssets(assetURL func(name string) string) (*Renderer, error) {
	r := &Renderer{pages: map[string]*template.Template{}}
	names := []string{"login", "dashboard", "costs", "vehicle-form", "vehicle", "record-form", "record", "reminders", "records", "archived", "odometer", "history", "history-print"}
	common, err := template.New("base.html").Funcs(funcs(assetURL)).ParseFS(files, "templates/base.html", "templates/partials.html", "templates/scenic.html", "templates/icons.html")
	if err != nil {
		return nil, err
	}
	for _, name := range names {
		t, err := common.Clone()
		if err != nil {
			return nil, err
		}
		if _, err = t.ParseFS(files, "templates/"+name+".html"); err != nil {
			return nil, err
		}
		r.pages[name] = t
	}
	return r, nil
}

func funcs(assetURL func(name string) string) template.FuncMap {
	return template.FuncMap{
		"coverCatalog": func() map[string]string {
			urls := make(map[string]string, len(scenicCatalog))
			for key, scene := range scenicCatalog {
				urls[key] = assetURL("scenic/" + scene + ".webp")
			}
			return urls
		},
		"autoCover": func(v model.Vehicle, editing bool) string {
			v.Cover = ""
			if !editing {
				v.PhotoKey = ""
			}
			return coverURL(v, assetURL)
		},
		"digits":      model.GroupDigits,
		"serviceIcon": serviceIcon,
		"cover":       func(v model.Vehicle) string { return coverURL(v, assetURL) },
		"initial": func(name string) string {
			for _, letter := range strings.TrimSpace(name) {
				return strings.ToUpper(string(letter))
			}
			return "?"
		},
		"date": func(t time.Time) string { return t.Format("Jan 2, 2006") },
		"iso":  func(t time.Time) string { return t.Format("2006-01-02") },
		"money": func(v *int64) string {
			if v == nil {
				return "—"
			}
			return Dollars(*v)
		},
		"cents":   Dollars,
		"perMile": PerMile,
		"num": func(v *int64) string {
			if v == nil {
				return "—"
			}
			return fmt.Sprintf("%d", *v)
		},
		"checked": func(v bool) template.HTMLAttr {
			if v {
				return template.HTMLAttr("checked")
			}
			return template.HTMLAttr("")
		},
		"selected": func(a, b any) template.HTMLAttr {
			if fmt.Sprint(a) == fmt.Sprint(b) {
				return template.HTMLAttr("selected")
			}
			return template.HTMLAttr("")
		},
		"query": func(v url.Values) template.URL {
			return template.URL(v.Encode()) //nolint:gosec // G203: url.Values.Encode already escapes the query.
		},
		"uploadLimit": func(n int64) string {
			if n%(1<<20) == 0 {
				return fmt.Sprintf("%d MiB", n>>20)
			}
			return model.GroupDigits(n) + " bytes"
		},
		"asset":     assetURL,
		"lower":     strings.ToLower,
		"lookupVIN": nhtsa.LookupVIN,
		"odometerForm": func(v model.Vehicle, ret string) OdometerForm {
			return OdometerForm{Vehicle: v, Return: ret}
		},
	}
}

func (r *Renderer) Render(w io.Writer, page string, data PageData) error {
	return r.RenderNamed(w, page, "base", data)
}

// RenderNamed also serves partials that take a narrower value, such as OdometerForm.
func (r *Renderer) RenderNamed(w io.Writer, page, name string, data any) error {
	t := r.pages[page]
	if t == nil {
		return fmt.Errorf("unknown page %s", page)
	}
	if pageData, ok := data.(PageData); ok {
		pageData.Page = page
		data = pageData
	}
	return t.ExecuteTemplate(w, name, data)
}
