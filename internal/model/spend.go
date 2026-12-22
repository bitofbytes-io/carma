package model

import (
	"errors"
	"fmt"
	"math"
	"strconv"
	"strings"
	"time"

	"github.com/google/uuid"
)

// SpendSummary is what a vehicle's service records cost this year through
// today, in the twelve months ending today, and over its whole history.
// Records without a cost are left out.
type SpendSummary struct {
	YearToDateCents, LifetimeCents int64
	// TrailingYearCents covers TrailingYearStart(today) through today.
	TrailingYearCents int64
	// TrailingYearRecords counts the priced records in that window, so a
	// recorded $0.00 total differs from no cost data.
	TrailingYearRecords int
	// PricedRecords counts the records that have a cost.
	PricedRecords int
	// Types breaks the totals down by service type, highest lifetime cost first.
	Types []ServiceTypeSpend
}

type ServiceTypeSpend struct {
	Name                                              string
	Records, TrailingYearRecords                      int
	YearToDateCents, LifetimeCents, TrailingYearCents int64
}

// TrailingYearStart is the first day of the twelve months ending today. On
// February 29 it is February 28 of the prior year, not the March 1 that
// AddDate would normalize to.
func TrailingYearStart(today time.Time) time.Time {
	start := today.AddDate(-1, 0, 0)
	if start.Month() != today.Month() {
		// The day does not exist in the prior year: use its month's last day.
		return start.AddDate(0, 0, -start.Day())
	}
	return start
}

// ErrInvalidCost is returned when a cost is empty, negative, has more than
// two decimal places, or does not fit in int64 cents.
var ErrInvalidCost = errors.New("cost must be a non-negative amount with at most two decimals")

// ParseCents parses a dollar amount as cents. A leading "$" and thousands
// commas are ignored. One decimal place is tenths of a dollar ("0.5" is 50
// cents). A third decimal is rejected rather than rounded. A leading minus
// is rejected, including "-0.50", which is not zero dollars.
func ParseCents(raw string) (int64, error) {
	raw = strings.TrimSpace(strings.TrimPrefix(strings.ReplaceAll(raw, ",", ""), "$"))
	dollars, fractionDigits, _ := strings.Cut(raw, ".")
	if dollars == "" || strings.HasPrefix(dollars, "-") || len(fractionDigits) > 2 {
		return 0, ErrInvalidCost
	}
	whole, err := strconv.ParseInt(dollars, 10, 64)
	if err != nil || whole < 0 {
		return 0, ErrInvalidCost
	}
	frac := int64(0)
	if len(fractionDigits) == 1 {
		fractionDigits += "0"
	}
	if fractionDigits != "" {
		frac, err = strconv.ParseInt(fractionDigits, 10, 64)
		if err != nil || strings.ContainsAny(fractionDigits, "+-") {
			return 0, ErrInvalidCost
		}
	}
	if whole > (math.MaxInt64-frac)/100 {
		return 0, ErrInvalidCost
	}
	return whole*100 + frac, nil
}

// FormatCents keeps the sign before the currency symbol. Splitting before
// negating avoids overflowing on the minimum signed integer.
func FormatCents(cents int64, symbol string) string {
	whole, fraction := cents/100, cents%100
	if cents < 0 {
		symbol = "-" + symbol
		whole = -whole
		fraction = -fraction
	}
	return fmt.Sprintf("%s%d.%02d", symbol, whole, fraction)
}

// AddCents adds two cent amounts. Sums that would overflow int64 saturate at
// the limits instead of wrapping. Service costs are non-negative, and a
// non-negative overflow caps at math.MaxInt64.
func AddCents(a, b int64) int64 {
	if b > 0 {
		if a > math.MaxInt64-b {
			return math.MaxInt64
		}
	} else if b < 0 {
		if a < math.MinInt64-b {
			return math.MinInt64
		}
	}
	return a + b
}

// VehicleSpend aggregates owner payments for one vehicle, including archived history.
type VehicleSpend struct {
	ID                             uuid.UUID
	Nickname                       string
	Archived                       bool
	Records, PricedRecords         int
	YearToDateCents, LifetimeCents int64
}
