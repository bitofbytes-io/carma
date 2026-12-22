package server

import (
	"net/http"
	"net/url"
	"strings"
	"testing"
)

func TestScenicCoverAndWarrantyRoundTrip(t *testing.T) {
	f := setup(t)
	fields := map[string]string{"nickname": "Truck", "year": "2026", "make": "Ford", "model": "Ranger", "cover": "", "plan_price": "1,500.10", "plan_start": "2025-01-01", "plan_end": "2031-12-31"}
	b, ct := multipartFormBody(t, fields, "photo", "original.jpg", []byte{0xff, 0xd8, 0xff, 0xe0, 0, 16})
	created := f.do(t, http.MethodPost, "/vehicles", b, ct)
	if created.Code != http.StatusSeeOther {
		t.Fatalf("create: %d", created.Code)
	}
	path := created.Header().Get("Location")
	check := func(path string, want ...string) {
		t.Helper()
		body := f.getOK(t, path)
		for _, part := range want {
			if !strings.Contains(body, part) {
				t.Fatalf("%s missing %q", path, part)
			}
		}
	}
	check("/", "/static/scenic/ranger.webp", "Truck", "Log service")
	check(path+"?view=details", "/static/scenic/ranger.webp", path+"/photo")
	fields["cover"] = "coast"
	b, ct = formBody(t, fields, "", nil)
	if r := f.do(t, http.MethodPost, path, b, ct); r.Code != http.StatusSeeOther {
		t.Fatalf("edit: %d", r.Code)
	}
	check(path+"?view=details", "/static/scenic/coast.webp", path+"/photo")
	check(path+"/edit", `value="$1500.10"`, `value="2025-01-01"`, `value="2031-12-31"`, `value="coast" checked`)
	oil := serviceTypeNamed(t, f, "Oil change")
	record := map[string]string{"service_type_id": oil.ID.String(), "occurred_on": "2026-01-01", "cost": "40.25", "plan_paid": "1600.20"}
	b, ct = formBody(t, record, "", nil)
	saved := f.do(t, http.MethodPost, path+"/records", b, ct)
	if saved.Code != http.StatusSeeOther {
		t.Fatalf("record: %d", saved.Code)
	}
	id := saved.Header().Get("Location")
	check(id, "Extended warranty paid", "$1600.20")
	check(path+"?view=costs", "$40.25", "$100.10")
	check(path+"?view=warranty&q=nomatch", "$1540.35", "$1640.45", "$100.10")
	check(id+"/edit", `name="plan_paid" placeholder="Optional" value="$1600.20"`)
	if strings.Contains(f.getOK(t, path+"/records/new?from="+strings.TrimPrefix(id, "/records/")), "1600.20") {
		t.Error("Log again copied a previous reimbursement")
	}
	edit := url.Values{"service_type_id": {oil.ID.String()}, "occurred_on": {"2026-01-01"}, "cost": {"0"}, "plan_paid": {"-1"}}
	if r := f.postForm(t, id, edit, false); r.Code != http.StatusBadRequest {
		t.Fatalf("negative payment: %d", r.Code)
	}
	edit.Set("plan_paid", "0")
	f.postRedirect(t, id, edit)
	check(path+"?view=warranty", "-$1500.10")
	for key, value := range map[string]string{"plan_price": "2.001", "plan_end": "2024-03-01", "cover": "../test"} {
		old := fields[key]
		fields[key] = value
		b, ct = formBody(t, fields, "", nil)
		if r := f.do(t, http.MethodPost, path, b, ct); r.Code != http.StatusBadRequest {
			t.Errorf("invalid %s: %d", key, r.Code)
		}
		fields[key] = old
	}
	check(path+"/edit", `value="$1500.10"`, `value="2031-12-31"`)
}
