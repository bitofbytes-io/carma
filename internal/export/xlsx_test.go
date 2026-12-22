package export

import (
	"bytes"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
	"github.com/xuri/excelize/v2"
)

func TestXLSXReadsBackTypedRowsAndTotals(t *testing.T) {
	outback, tacoma := uuid.New(), uuid.New()
	oil, tires, driveway := int64(8900), int64(45050), int64(0)
	miles := int64(55000)
	laterMiles := int64(61000)
	warrantyMiles := int64(36000)
	warrantyUntil := time.Date(2028, 11, 14, 0, 0, 0, 0, time.UTC)
	records := []model.Record{
		{VehicleID: outback, VehicleName: "Outback", OccurredOn: time.Date(2025, 11, 14, 22, 0, 0, 0, time.FixedZone("EDT", -4*3600)), ServiceTypeName: "Oil change", OdometerMiles: &miles, CostCents: &oil, Vendor: "Jiffy Lube", WorkType: model.WorkMaintenance, MaintenancePaidCents: new(int64(12345)), WarrantyUntilOn: &warrantyUntil, WarrantyUntilMiles: &warrantyMiles},
		{VehicleID: outback, VehicleName: "Outback", OccurredOn: time.Date(2026, 1, 20, 0, 0, 0, 0, time.UTC), ServiceTypeName: "Tire rotation", Vendor: "=cmd|' /C calc'!A0"},
		{VehicleID: tacoma, VehicleName: "Tacoma/North?", OccurredOn: time.Date(2026, 5, 2, 0, 0, 0, 0, time.UTC), ServiceTypeName: "Tires", OdometerMiles: &laterMiles, CostCents: &tires, Vendor: "Tire Barn"},
		{VehicleID: tacoma, VehicleName: "Tacoma/North?", OccurredOn: time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC), ServiceTypeName: "Inspection", CostCents: &driveway, Vendor: "DIY"},
	}

	book := readWorkbook(t, records)
	sheets := book.GetSheetList()
	if len(sheets) != 2 || sheets[0] != "Outback" || sheets[1] != "Tacoma North" {
		t.Fatalf("sheets=%v", sheets)
	}

	rows, err := book.GetRows("Outback")
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 4 || strings.Join(rows[0], "|") != "Date|Odometer|Service|Vendor|Cost|Warranty until|Warranty miles|Work type|Extended warranty paid|Maintenance package paid" {
		t.Fatalf("header rows=%v", rows)
	}
	assertDateCell(t, book, "Outback", "F2", "2028-11-14")
	assertNumber(t, book, "Outback", "G2", "36000")
	assertNumber(t, book, "Outback", "J2", "123.45")
	if rows[1][7] != "Maintenance" || rows[1][8] != "" {
		t.Fatal(rows[1])
	}
	for _, cell := range []string{"F3", "G3"} {
		if value, err := book.GetCellValue("Outback", cell); err != nil || value != "" {
			t.Fatalf("missing warranty %s=%q err=%v", cell, value, err)
		}
	}
	assertDateCell(t, book, "Outback", "A2", "2025-11-14")
	assertNumber(t, book, "Outback", "B2", "55000")
	assertText(t, book, "Outback", "C2", "Oil change")
	assertText(t, book, "Outback", "D3", "=cmd|' /C calc'!A0")
	assertCurrency(t, book, "Outback", "E2", "89.00", false)
	if value, err := book.GetCellValue("Outback", "B3"); err != nil || value != "" {
		t.Fatalf("missing odometer=%q err=%v", value, err)
	}
	if value, err := book.GetCellValue("Outback", "E3"); err != nil || value != "" {
		t.Fatalf("missing cost=%q err=%v", value, err)
	}
	assertCurrency(t, book, "Outback", "E4", "89.00", true)
	if rows[3][0] != "Total" {
		t.Fatalf("total label=%q", rows[3][0])
	}

	assertDateCell(t, book, "Tacoma North", "A2", "2026-05-02")
	assertCurrency(t, book, "Tacoma North", "E2", "450.50", false)
	assertCurrency(t, book, "Tacoma North", "E3", "0.00", false)
	assertCurrency(t, book, "Tacoma North", "E4", "450.50", true)
}

func readWorkbook(t *testing.T, records []model.Record) *excelize.File {
	t.Helper()
	var buf bytes.Buffer
	if err := XLSX(&buf, records); err != nil {
		t.Fatal(err)
	}
	book, err := excelize.OpenReader(bytes.NewReader(buf.Bytes()))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = book.Close() })
	return book
}

func TestXLSXEmptyWorkbook(t *testing.T) {
	book := readWorkbook(t, nil)
	rows, err := book.GetRows("Service history")
	if err != nil || len(rows) != 2 || rows[1][0] != "Total" {
		t.Fatalf("empty rows=%v err=%v sheets=%v", rows, err, book.GetSheetList())
	}
	if value, err := book.GetCellValue("Service history", "E2"); err != nil || value != "" {
		t.Fatalf("empty total cost=%q err=%v", value, err)
	}
}

func TestXLSXSheetNames(t *testing.T) {
	long := strings.Repeat("A", 40)
	cut := strings.Repeat("B", 30) + "'C"
	suffixCut := strings.Repeat("C", 26) + "'DDDD"
	emoji := strings.Repeat("😀", 15)
	cases := []struct{ vehicle, want string }{
		{"  ", "Vehicle"},
		{"':/\\?*[]'", "Vehicle (2)"},
		{"vehicle", "vehicle (3)"},
		{"'Outback'", "Outback"},
		{"Dan's Outback", "Dan's Outback"},
		{"’Outback’", "’Outback’"},
		{`a:b\c/d?e*f[g]h`, "a b c d e f g h"},
		{long, strings.Repeat("A", 31)},
		{long, strings.Repeat("A", 27) + " (2)"},
		{cut, strings.Repeat("B", 30)},
		{strings.Repeat("B", 30), strings.Repeat("B", 27) + " (2)"},
		{suffixCut, suffixCut},
		{suffixCut, strings.Repeat("C", 26) + " (2)"},
		{strings.Repeat("D", 29) + " 'BC", strings.Repeat("D", 29)},
		{emoji + "😀", emoji},
		{emoji + "'Z", strings.Repeat("😀", 13) + " (2)"},
	}
	records := make([]model.Record, len(cases))
	for i, tc := range cases {
		records[i] = model.Record{
			VehicleID:   uuid.New(),
			VehicleName: tc.vehicle,
			OccurredOn:  time.Date(2026, 1, 2, 0, 0, 0, 0, time.UTC),
		}
	}
	book := readWorkbook(t, records)
	sheets := book.GetSheetList()
	if len(sheets) != len(cases) {
		t.Fatalf("sheets=%q", sheets)
	}
	for i, sheet := range sheets {
		if sheet != cases[i].want {
			t.Errorf("vehicle %q got sheet %q, want %q", cases[i].vehicle, sheet, cases[i].want)
		}
		rows, err := book.GetRows(sheet)
		if err != nil || len(rows) != 3 || rows[2][0] != "Total" {
			t.Fatalf("sheet %q rows=%v err=%v", sheet, rows, err)
		}
	}
}

func TestUniqueSheetNameMakesRoomForTwoDigitSuffix(t *testing.T) {
	used := map[string]struct{}{}
	name := strings.Repeat("A", 31)
	for range 9 {
		uniqueSheetName(name, used)
	}
	if got := uniqueSheetName(name, used); got != strings.Repeat("A", 26)+" (10)" {
		t.Fatalf("tenth sheet=%q", got)
	}
}

func TestXLSXPropagatesWriteError(t *testing.T) {
	want := errWrite
	if err := XLSX(failingWriter{err: want}, nil); err == nil {
		t.Fatal("expected write error")
	}
}

var errWrite = writeError{}

type writeError struct{}

func (writeError) Error() string { return "write failed" }

func rawNumber(t *testing.T, book *excelize.File, sheet, cell string) string {
	t.Helper()
	kind, err := book.GetCellType(sheet, cell)
	// Excel defaults to numeric when the cell has no explicit type.
	if err != nil || (kind != excelize.CellTypeUnset && kind != excelize.CellTypeNumber) {
		t.Fatalf("%s %s expected numeric cell, type=%v err=%v", sheet, cell, kind, err)
	}
	raw, err := book.GetCellValue(sheet, cell, excelize.Options{RawCellValue: true})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func assertNumber(t *testing.T, book *excelize.File, sheet, cell, want string) {
	t.Helper()
	if got := rawNumber(t, book, sheet, cell); got != want {
		t.Fatalf("%s %s number=%q want=%q", sheet, cell, got, want)
	}
}

func assertDateCell(t *testing.T, book *excelize.File, sheet, cell, want string) {
	t.Helper()
	raw := rawNumber(t, book, sheet, cell)
	serial, err := strconv.ParseFloat(raw, 64)
	if err != nil {
		t.Fatalf("%s %s raw=%q err=%v", sheet, cell, raw, err)
	}
	got, err := excelize.ExcelDateToTime(serial, false)
	if err != nil || got.Format("2006-01-02") != want {
		t.Fatalf("%s %s date=%v raw=%s err=%v want=%s", sheet, cell, got, raw, err, want)
	}
	style, err := cellStyle(book, sheet, cell)
	if err != nil || style.CustomNumFmt == nil || *style.CustomNumFmt != xlsxDateFormat {
		t.Fatalf("%s %s date format=%v err=%v", sheet, cell, style, err)
	}
}

func assertCurrency(t *testing.T, book *excelize.File, sheet, cell, want string, total bool) {
	t.Helper()
	assertNumber(t, book, sheet, cell, want)
	style, err := cellStyle(book, sheet, cell)
	if err != nil || style.CustomNumFmt == nil || *style.CustomNumFmt != xlsxCostFormat {
		t.Fatalf("%s %s cost format=%v err=%v", sheet, cell, style, err)
	}
	if total && (style.Font == nil || !style.Font.Bold) {
		t.Fatalf("%s %s total cost is not bold", sheet, cell)
	}
}

func assertText(t *testing.T, book *excelize.File, sheet, cell, want string) {
	t.Helper()
	kind, err := book.GetCellType(sheet, cell)
	if err != nil || kind != excelize.CellTypeSharedString {
		t.Fatalf("%s %s type=%v err=%v", sheet, cell, kind, err)
	}
	got, err := book.GetCellValue(sheet, cell)
	if err != nil || got != want {
		t.Fatalf("%s %s text=%q err=%v want=%q", sheet, cell, got, err, want)
	}
}

func cellStyle(book *excelize.File, sheet, cell string) (*excelize.Style, error) {
	id, err := book.GetCellStyle(sheet, cell)
	if err != nil {
		return nil, err
	}
	return book.GetStyle(id)
}
