package server

import (
	"bytes"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"reflect"
	"regexp"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/bitofbytes-io/carma/internal/repository"
	"github.com/google/uuid"
)

func TestMultipartTotalLimitIsEnforced(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	f.s.cfg.MaxMultipartBytes = 1024
	oil := serviceTypeNamed(t, f, "Oil change")
	fields := map[string]string{"occurred_on": "2026-07-30", "service_type_id": oil.ID.String()}
	b, ct := formBody(t, fields, "large.pdf", append([]byte("%PDF-"), bytes.Repeat([]byte("x"), 2048)...))
	w := f.do(t, "POST", "/vehicles/"+v.ID.String()+"/records", b, ct)
	if w.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("got %d: %s", w.Code, w.Body.String())
	}
	rows, err := f.store.ListRecords(t.Context(), model.RecordQuery{VehicleID: &v.ID})
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 0 {
		t.Fatal("oversized request created a record")
	}
}

func TestRecordEditUsesBrowserFormEncoding(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	types, err := f.store.ListServiceTypes(t.Context())
	if err != nil || len(types) < 2 {
		t.Fatalf("types=%v err=%v", types, err)
	}
	odo := int64(100)
	cost := int64(500)
	rec := model.Record{ID: uuid.New(), VehicleID: v.ID, ServiceTypeID: types[0].ID, CreatedBy: f.user.ID, OccurredOn: time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC), OdometerMiles: &odo, CostCents: &cost, Vendor: "Before", CreatedAt: f.s.now(), UpdatedAt: f.s.now()}
	if _, err := f.store.CreateRecord(t.Context(), rec, nil, f.s.today()); err != nil {
		t.Fatal(err)
	}
	form := f.do(t, "GET", "/records/"+rec.ID.String()+"/edit", nil, "")
	if form.Code != 200 || strings.Contains(form.Body.String(), `enctype="multipart/form-data"`) {
		t.Fatalf("edit form must be urlencoded: %d %s", form.Code, form.Body.String())
	}
	values := url.Values{"occurred_on": {"2026-02-03"}, "service_type_id": {types[1].ID.String()}, "odometer": {"250"}, "cost": {"12.34"}, "vendor": {"After"}, "notes": {"Edited through form"}}
	for _, id := range []string{"bad-id", uuid.NewString()} {
		if w := f.postForm(t, "/records/"+id, values, false); w.Code != http.StatusNotFound {
			t.Fatalf("edit of missing record %s: %d", id, w.Code)
		}
	}
	w := f.postForm(t, "/records/"+rec.ID.String(), values, false)
	if w.Code != http.StatusSeeOther {
		t.Fatalf("edit: %d %s", w.Code, w.Body.String())
	}
	updated, _, err := f.store.GetRecord(t.Context(), rec.ID)
	if err != nil || updated.Vendor != "After" || updated.Notes != "Edited through form" || updated.ServiceTypeID != types[1].ID || updated.OdometerMiles == nil || *updated.OdometerMiles != 250 || updated.CostCents == nil || *updated.CostCents != 1234 || updated.OccurredOn.Format("2006-01-02") != "2026-02-03" {
		t.Fatalf("updated=%+v err=%v", updated, err)
	}
}

func TestCreateServiceTypeAllowsOnlySafeReturnTargets(t *testing.T) {
	f := setup(t)
	for i, tc := range []struct {
		name, target, want string
	}{
		{name: "safe relative", target: "/vehicles/123/records/new?from=custom", want: "/vehicles/123/records/new?from=custom"},
		{name: "external", target: "https://evil.example/steal", want: "/"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			values := url.Values{"name": {"Return Target " + strconv.Itoa(i)}, "return_to": {tc.target}}
			response := f.postForm(t, "/service-types", values, false)
			if response.Code != http.StatusSeeOther || response.Header().Get("Location") != tc.want {
				t.Fatalf("target=%q status=%d location=%q", tc.target, response.Code, response.Header().Get("Location"))
			}
		})
	}
}

func TestHTMXRecordPartialAndFilterAttributes(t *testing.T) {
	f := setup(t)
	v := createVehicle(t, f)
	types, err := f.store.ListServiceTypes(t.Context())
	if err != nil || len(types) < 2 {
		t.Fatalf("types=%v err=%v", types, err)
	}
	now := f.s.now()
	for i, vendor := range []string{"Alpha Shop", "Beta Garage"} {
		if _, err := f.store.CreateRecord(t.Context(), model.Record{ID: uuid.New(), VehicleID: v.ID, ServiceTypeID: types[i].ID, CreatedBy: f.user.ID, OccurredOn: time.Date(2026, 1, i+1, 0, 0, 0, 0, time.UTC), Vendor: vendor, CreatedAt: now.Add(time.Duration(i) * time.Second)}, nil, f.s.today()); err != nil {
			t.Fatal(err)
		}
	}
	full := f.do(t, "GET", "/vehicles/"+v.ID.String(), nil, "")
	body := full.Body.String()
	// Search is live. Let users combine filters in the menu before Apply swaps the section.
	for _, want := range []string{`"historyCacheSize":0`, `"refreshOnHistoryMiss":true`, `hx-trigger="submit, input changed delay:300ms target:#records-search"`, `hx-push-url="true"`, `hx-target="#records-section"`} {
		if !strings.Contains(body, want) {
			t.Fatalf("missing %s", want)
		}
	}
	global := f.getOK(t, "/records")
	for _, want := range []string{`<h1>All records</h1>`, `hx-get="/records"`, `href="/records/export.csv?"`, `href="/records/export.xlsx?"`} {
		if !strings.Contains(global, want) {
			t.Fatalf("global records missing %s", want)
		}
	}
	req := httptest.NewRequest("GET", "http://example.com/vehicles/"+v.ID.String()+"?q=Beta", nil)
	req.Header.Set("HX-Request", "true")
	w := f.serve(req)
	if w.Code != http.StatusOK {
		t.Fatalf("partial status %d", w.Code)
	}
	body = w.Body.String()
	if strings.Contains(body, "<html") || !strings.Contains(body, `id="records-list"`) || !strings.Contains(body, types[1].Name) || strings.Count(body, `class="record-row" href=`) != 1 || strings.Contains(body, "ZgotmplZ") || !strings.Contains(body, "export.csv?q=Beta") || !strings.Contains(body, "export.xlsx?q=Beta") {
		t.Fatalf("bad partial: %s", body)
	}
	req = httptest.NewRequest(http.MethodGet, "/records?direction=asc", nil)
	req.Header.Set("HX-Request", "true")
	w = f.serve(req)
	body = w.Body.String()
	first, second := strings.Index(body, "Jan 1, 2026"), strings.Index(body, "Jan 2, 2026")
	if w.Code != http.StatusOK || strings.Contains(body, "<html") || !strings.Contains(body, `value="asc" selected`) || first < 0 || second <= first {
		t.Fatalf("expected oldest first in global partial: %d %s", w.Code, body)
	}
}

func TestRecordPreviewAndHistoryRestore(t *testing.T) {
	f := setup(t)
	record, _ := createAttachment(t, f)
	recordURL := "/records/" + record.ID.String()
	for _, path := range []string{"/records", "/vehicles/" + record.VehicleID.String() + "?view=records", recordURL} {
		req := httptest.NewRequest(http.MethodGet, path, nil)
		req.Header.Set("HX-Request", "true")
		req.Header.Set("HX-History-Restore-Request", "true")
		w := f.serve(req)
		if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "<html") {
			t.Errorf("history restore for %s needs a full page, got status %d", path, w.Code)
		}
	}
	req := httptest.NewRequest(http.MethodGet, recordURL, nil)
	req.Header.Set("HX-Request", "true")
	req.Header.Set("HX-Target", "record-preview")
	w := f.serve(req)
	if w.Code != http.StatusOK || !strings.Contains(w.Body.String(), "Record details") || strings.Contains(w.Body.String(), "<html") {
		t.Errorf("expected a standalone record preview, got status %d", w.Code)
	}
	if w.Header().Get("Cache-Control") != "no-store" {
		t.Error("preview must not be cached as a full record")
	}
}

func TestConfirmedDestructivePostsRedirectHTMXRequests(t *testing.T) {
	f := setup(t)
	record, attachment := createAttachment(t, f)
	for _, test := range []struct{ path, target string }{
		{"/attachments/" + attachment.ID.String() + "/delete", "/records/" + record.ID.String()},
		{"/records/" + record.ID.String() + "/delete", "/vehicles/" + record.VehicleID.String()},
		{"/vehicles/" + record.VehicleID.String() + "/archive", "/"},
	} {
		response := f.postForm(t, test.path, nil, true)
		if response.Code != http.StatusOK || response.Header().Get("HX-Redirect") != test.target || response.Header().Get("Location") != "" {
			t.Fatalf("%s: status=%d hx-redirect=%q location=%q", test.path, response.Code, response.Header().Get("HX-Redirect"), response.Header().Get("Location"))
		}
	}
	if _, _, err := f.store.GetRecord(t.Context(), record.ID); !errors.Is(err, repository.ErrNotFound) {
		t.Fatalf("record not deleted: %v", err)
	}
	if archived, _ := f.store.ListVehicles(t.Context(), true, f.s.today()); len(archived) != 1 {
		t.Fatalf("vehicle not archived: %+v", archived)
	}
}

// Ordering, blank names, and deduplication across vehicles are covered by
// TestListVendorsDistinctAndMostRecentFirst.
func TestRecordFormSuggestsPreviousVendors(t *testing.T) {
	f := setup(t)
	outback := createVehicle(t, f)
	oil := serviceTypeNamed(t, f, "Oil change")
	now := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	latestJiffy := uuid.New()
	for _, row := range []model.Record{
		{ID: latestJiffy, VehicleID: outback.ID, ServiceTypeID: oil.ID, CreatedBy: f.user.ID, OccurredOn: time.Date(2026, 8, 12, 0, 0, 0, 0, time.UTC), Vendor: "Jiffy Lube", CreatedAt: now},
		{ID: uuid.New(), VehicleID: outback.ID, ServiceTypeID: oil.ID, CreatedBy: f.user.ID, OccurredOn: time.Date(2026, 2, 1, 0, 0, 0, 0, time.UTC), Vendor: `O'Reilly & "Sons"`, CreatedAt: now},
	} {
		if _, err := f.store.CreateRecord(t.Context(), row, nil, f.s.today()); err != nil {
			t.Fatal(err)
		}
	}
	hasVendor := func(page, vendor string) bool {
		return vendorInputValue(page, vendor) && strings.Contains(page, `list="vendor-list"`) && strings.Contains(page, `<option value="Jiffy Lube"`)
	}

	records := "/vehicles/" + outback.ID.String() + "/records"
	for _, tc := range []struct {
		name, form, submit, vendor string
		urlencoded                 bool
	}{
		{name: "new record", form: records + "/new", submit: "/coverage" + records},
		{name: "edit", form: "/records/" + latestJiffy.String() + "/edit", submit: "/coverage/records/" + latestJiffy.String(), vendor: "Jiffy Lube", urlencoded: true},
		{name: "log again", form: records + "/new?from=" + latestJiffy.String(), submit: "/coverage" + records + "?from=" + latestJiffy.String(), vendor: "Jiffy Lube"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			form := f.getOK(t, tc.form)
			if !hasVendor(form, tc.vendor) {
				t.Fatalf("form missing vendor suggestions: %s", form)
			}

			fields := map[string]string{"occurred_on": "", "service_type_id": oil.ID.String(), "vendor": tc.vendor}
			var response *httptest.ResponseRecorder
			if tc.urlencoded {
				values := url.Values{}
				for key, value := range fields {
					values.Set(key, value)
				}
				response = f.postForm(t, tc.submit, values, false)
			} else {
				body, contentType := formBody(t, fields, "", nil)
				response = f.do(t, http.MethodPost, tc.submit, body, contentType)
			}
			page := response.Body.String()
			if response.Code != http.StatusBadRequest || !strings.Contains(page, "Date is required.") || !hasVendor(page, tc.vendor) || strings.Contains(page, "0001-01-01") || !strings.Contains(page, `action="`+tc.submit+`"`) || strings.Contains(page, "?from=") != strings.Contains(tc.submit, "?from=") {
				t.Fatalf("validation error missing vendor suggestions: %d %s", response.Code, page)
			}
		})
	}
}

func TestLogAgainPrefillsNewRecordAndLeavesSourceUnchanged(t *testing.T) {
	f := setup(t)
	vehicle := createVehicleWithOdometer(t, f, "Outback", "70100")
	other := createVehicleWithOdometer(t, f, "Tacoma", "12000")
	oil := serviceTypeNamed(t, f, "Oil change")
	notes := "0W-20 full synthetic, filter #7317"
	body, contentType := formBody(t, map[string]string{
		"occurred_on":     "2026-06-12",
		"service_type_id": oil.ID.String(),
		"odometer":        "62410",
		"cost":            "89.00",
		"vendor":          "Jiffy Lube",
		"notes":           notes,
	}, "receipt.pdf", []byte("%PDF-1.7\nreceipt"))
	created := f.do(t, http.MethodPost, "/vehicles/"+vehicle.ID.String()+"/records", body, contentType)
	if created.Code != http.StatusSeeOther {
		t.Fatalf("create record: %d %s", created.Code, created.Body.String())
	}
	source := onlyRecord(t, f, vehicle.ID)
	snapshot := func() (model.Record, []model.Attachment) {
		t.Helper()
		record, attachments, err := f.store.GetRecord(t.Context(), source.ID)
		if err != nil {
			t.Fatal(err)
		}
		return record, attachments
	}
	before, beforeFiles := snapshot()
	if len(beforeFiles) != 1 || beforeFiles[0].OriginalFilename != "receipt.pdf" {
		t.Fatalf("source files=%+v", beforeFiles)
	}
	assertSourceUnchanged := func() {
		t.Helper()
		after, afterFiles := snapshot()
		if !reflect.DeepEqual(after, before) || !reflect.DeepEqual(afterFiles, beforeFiles) {
			t.Fatalf("source record changed\nbefore=%+v %+v\nafter=%+v %+v", before, beforeFiles, after, afterFiles)
		}
	}
	assertRecordCount := func(want int) {
		t.Helper()
		if rows, err := f.store.ListRecords(t.Context(), model.RecordQuery{}); err != nil || len(rows) != want {
			t.Fatalf("records=%+v err=%v, want %d", rows, err, want)
		}
	}

	detail := f.do(t, http.MethodGet, "/records/"+source.ID.String(), nil, "")
	logAgain := "/vehicles/" + vehicle.ID.String() + "/records/new?from=" + source.ID.String()
	if detail.Code != http.StatusOK || !strings.Contains(detail.Body.String(), `<a class="secondary" href="`+logAgain+`">Log again</a>`) {
		t.Fatalf("record page missing Log again: %d %s", detail.Code, detail.Body.String())
	}

	// Both the prefilled form and its validation rerender repeat the source.
	repeated := []string{
		`<option value="` + oil.ID.String() + `" selected>Oil change</option>`,
		`name="odometer" value="70100"`,
		`value="$89.00"`,
		`<textarea name="notes">` + notes + `</textarea>`,
		`action="/coverage/vehicles/` + vehicle.ID.String() + `/records?from=` + source.ID.String() + `"`,
		`name="return_to" value="` + logAgain + `"`,
	}
	form := f.do(t, http.MethodGet, logAgain, nil, "")
	if form.Code != http.StatusOK {
		t.Fatalf("log again: %d %s", form.Code, form.Body.String())
	}
	page := form.Body.String()
	for _, want := range append([]string{
		`<h1>Log service</h1>`, `<h2>Outback</h2>`,
		`enctype="multipart/form-data"`,
		`name="occurred_on" required value="2026-07-31"`,
		`name="cost" placeholder="89.00" value="$89.00"`,
		`>Save record</button>`,
	}, repeated...) {
		if !strings.Contains(page, want) {
			t.Fatalf("prefilled form missing %s\n%s", want, page)
		}
	}
	if !vendorInputValue(page, "Jiffy Lube") {
		t.Fatalf("vendor was not prefilled:\n%s", page)
	}
	for _, absent := range []string{"2026-06-12", "62410", "receipt.pdf", `action="/coverage/records/` + source.ID.String() + `"`} {
		if strings.Contains(page, absent) {
			t.Fatalf("prefilled form copied %s\n%s", absent, page)
		}
	}

	blank := f.getOK(t, "/vehicles/"+vehicle.ID.String()+"/records/new")
	if !strings.Contains(blank, `name="odometer" value=""`) || vendorInputValue(blank, "Jiffy Lube") || strings.Contains(blank, "70100") || !strings.Contains(blank, `value="/vehicles/`+vehicle.ID.String()+`/records/new"`) {
		t.Fatalf("blank form was prefilled:\n%s", blank)
	}

	for _, path := range []string{
		"/vehicles/" + vehicle.ID.String() + "/records/new?from=" + uuid.NewString(),
		"/vehicles/" + vehicle.ID.String() + "/records/new?from=custom",
		"/vehicles/" + other.ID.String() + "/records/new?from=" + source.ID.String(),
	} {
		if response := f.do(t, http.MethodGet, path, nil, ""); response.Code != http.StatusNotFound {
			t.Fatalf("%s: %d %s", path, response.Code, response.Body.String())
		}
	}
	assertRecordCount(1)
	assertSourceUnchanged()

	submission := map[string]string{
		"occurred_on":     "",
		"service_type_id": oil.ID.String(),
		"odometer":        "70100",
		"cost":            "$89.00",
		"vendor":          "Jiffy Lube",
		"notes":           notes,
	}
	invalid, contentType := formBody(t, submission, "", nil)
	rejected := f.do(t, http.MethodPost, "/vehicles/"+vehicle.ID.String()+"/records?from="+source.ID.String(), invalid, contentType)
	page = rejected.Body.String()
	if rejected.Code != http.StatusBadRequest || !strings.Contains(page, "Date is required.") || !vendorInputValue(page, "Jiffy Lube") {
		t.Fatalf("validation error dropped the repeat: %d %s", rejected.Code, page)
	}
	for _, want := range repeated {
		if !strings.Contains(page, want) {
			t.Fatalf("validation error missing %s\n%s", want, page)
		}
	}
	assertRecordCount(1)
	assertSourceUnchanged()

	submission["occurred_on"] = "2026-07-31"
	again, contentType := formBody(t, submission, "", nil)
	saved := f.do(t, http.MethodPost, "/vehicles/"+vehicle.ID.String()+"/records", again, contentType)
	if saved.Code != http.StatusSeeOther {
		t.Fatalf("submit: %d %s", saved.Code, saved.Body.String())
	}
	newID, err := uuid.Parse(strings.TrimPrefix(saved.Header().Get("Location"), "/records/"))
	if err != nil || newID == source.ID {
		t.Fatalf("location=%q err=%v", saved.Header().Get("Location"), err)
	}
	repeat, repeatFiles, err := f.store.GetRecord(t.Context(), newID)
	if err != nil || repeat.ServiceTypeID != oil.ID || repeat.Vendor != "Jiffy Lube" || repeat.Notes != notes || repeat.OccurredOn.Format("2006-01-02") != "2026-07-31" || repeat.OdometerMiles == nil || *repeat.OdometerMiles != 70100 || repeat.CostCents == nil || *repeat.CostCents != 8900 || len(repeatFiles) != 0 || repeat.AttachmentCount != 0 {
		t.Fatalf("saved repeat=%+v files=%+v err=%v", repeat, repeatFiles, err)
	}
	assertSourceUnchanged()
}

// Log again fills the latest known mileage: the higher of the vehicle's stored
// mileage and any record, including records later than the source.
func TestLogAgainPrefillsLatestKnownMileage(t *testing.T) {
	f := setup(t)
	oil := serviceTypeNamed(t, f, "Oil change")
	tires := serviceTypeNamed(t, f, "Tire rotation")
	for _, tc := range []struct {
		name, stored  string
		source, later *int64
		want          string
	}{
		{name: "missing"},
		{name: "source only", source: i64p(62410), want: "62410"},
		{name: "stored", stored: "70100", source: i64p(62410), want: "70100"},
		{name: "higher record", stored: "50000", source: i64p(80000), want: "80000"},
		{name: "later record", stored: "60000", source: i64p(62410), later: i64p(71000), want: "71000"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			vehicle := createVehicleWithOdometer(t, f, tc.name, tc.stored)
			now := f.s.now()
			source := model.Record{ID: uuid.New(), VehicleID: vehicle.ID, ServiceTypeID: oil.ID, CreatedBy: f.user.ID, OccurredOn: time.Date(2026, 6, 12, 0, 0, 0, 0, time.UTC), OdometerMiles: tc.source, Vendor: "Jiffy Lube", CreatedAt: now, UpdatedAt: now}
			if _, err := f.store.CreateRecord(t.Context(), source, nil, f.s.today()); err != nil {
				t.Fatal(err)
			}
			if tc.later != nil {
				later := model.Record{ID: uuid.New(), VehicleID: vehicle.ID, ServiceTypeID: tires.ID, CreatedBy: f.user.ID, OccurredOn: time.Date(2026, 7, 20, 0, 0, 0, 0, time.UTC), OdometerMiles: tc.later, Vendor: "Discount Tire", CreatedAt: now, UpdatedAt: now}
				if _, err := f.store.CreateRecord(t.Context(), later, nil, f.s.today()); err != nil {
					t.Fatal(err)
				}
			}
			form := f.do(t, http.MethodGet, "/vehicles/"+vehicle.ID.String()+"/records/new?from="+source.ID.String(), nil, "")
			page := form.Body.String()
			if form.Code != http.StatusOK || !strings.Contains(page, `name="odometer" value="`+tc.want+`"`) || !vendorInputValue(page, "Jiffy Lube") || !strings.Contains(page, `<option value="`+oil.ID.String()+`" selected>Oil change</option>`) {
				t.Fatalf("prefill used the wrong mileage or source: %d %s", form.Code, page)
			}
		})
	}
}

func createVehicleWithOdometer(t *testing.T, f fixture, nickname, miles string) model.Vehicle {
	t.Helper()
	body, contentType := formBody(t, map[string]string{"nickname": nickname, "current_odometer": miles}, "", nil)
	response := f.do(t, http.MethodPost, "/vehicles", body, contentType)
	if response.Code != http.StatusSeeOther {
		t.Fatalf("create vehicle: %d %s", response.Code, response.Body.String())
	}
	vehicles, err := f.store.ListVehicles(t.Context(), false, f.s.today())
	if err != nil {
		t.Fatal(err)
	}
	for _, vehicle := range vehicles {
		if vehicle.Nickname == nickname {
			return vehicle
		}
	}
	t.Fatalf("vehicle %s not stored", nickname)
	return model.Vehicle{}
}

func serviceTypeNamed(t *testing.T, f fixture, name string) model.ServiceType {
	t.Helper()
	types, err := f.store.ListServiceTypes(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, serviceType := range types {
		if serviceType.Name == name {
			return serviceType
		}
	}
	t.Fatalf("missing service type %s", name)
	return model.ServiceType{}
}

func onlyRecord(t *testing.T, f fixture, vehicleID uuid.UUID) model.Record {
	t.Helper()
	rows, err := f.store.ListRecords(t.Context(), model.RecordQuery{VehicleID: &vehicleID})
	if err != nil || len(rows) != 1 {
		t.Fatalf("records=%+v err=%v", rows, err)
	}
	return rows[0]
}

func vendorInputValue(body, value string) bool {
	for _, tag := range regexp.MustCompile(`<input\b[^>]*>`).FindAllString(body, -1) {
		if strings.Contains(tag, `name="vendor"`) && strings.Contains(tag, `value="`+value+`"`) {
			return true
		}
	}
	return false
}

func TestRecordQueryParsesSearchDateAndDirection(t *testing.T) {
	r := httptest.NewRequest("GET", "http://x/?q=oil&from=2026-01-01&direction=asc", nil)
	q := recordQuery(r, nil)
	if q.Search != "oil" || q.Desc || q.From == nil {
		t.Fatalf("%+v", q)
	}
}
