package export

import (
	"encoding/csv"
	"github.com/bitofbytes-io/carma/internal/model"
	"io"
	"strconv"
	"unicode"
)

func CSV(w io.Writer, records []model.Record) error {
	c := csv.NewWriter(w)
	if err := c.Write([]string{"vehicle", "date", "service type", "odometer", "cost", "vendor", "notes", "receipt count", "logged by", "warranty until date", "warranty until miles", "work type", "extended warranty paid", "maintenance package paid"}); err != nil {
		return err
	}
	for _, r := range records {
		var odo, warrantyDate, warrantyMiles string
		if r.WarrantyUntilOn != nil {
			warrantyDate = r.WarrantyUntilOn.Format("2006-01-02")
		}
		if r.WarrantyUntilMiles != nil {
			warrantyMiles = strconv.FormatInt(*r.WarrantyUntilMiles, 10)
		}
		if r.OdometerMiles != nil {
			odo = strconv.FormatInt(*r.OdometerMiles, 10)
		}
		if err := c.Write([]string{spreadsheetText(r.VehicleName), r.OccurredOn.Format("2006-01-02"), spreadsheetText(r.ServiceTypeName), odo, optionalCents(r.CostCents), spreadsheetText(r.Vendor), spreadsheetText(r.Notes), strconv.Itoa(r.AttachmentCount), spreadsheetText(r.CreatedByName), warrantyDate, warrantyMiles, r.WorkLabel(), optionalCents(r.PlanPaidCents), optionalCents(r.MaintenancePaidCents)}); err != nil {
			return err
		}
	}
	c.Flush()
	return c.Error()
}

func optionalCents(cents *int64) string {
	if cents == nil {
		return ""
	}
	return formatCents(*cents)
}

func formatCents(cents int64) string {
	return model.FormatCents(cents, "")
}

func spreadsheetText(value string) string {
	for _, character := range value {
		if unicode.IsSpace(character) {
			continue
		}
		switch character {
		case '=', '+', '-', '@':
			return "'" + value
		default:
			return value
		}
	}
	return value
}
