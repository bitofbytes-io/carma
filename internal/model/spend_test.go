package model

import (
	"errors"
	"math"
	"testing"
)

func TestParseCents(t *testing.T) {
	tests := []struct {
		name    string
		raw     string
		want    int64
		wantErr bool
	}{
		{name: "zero dollars", raw: "0", want: 0},
		{name: "zero with cents", raw: "0.00", want: 0},
		{name: "zero with one decimal", raw: "0.0", want: 0},
		{name: "whole dollars", raw: "12", want: 1200},
		{name: "dollar sign", raw: "$89.00", want: 8900},
		{name: "dollar sign and space", raw: "$ 89", want: 8900},
		{name: "thousands commas", raw: "1,234.50", want: 123450},
		{name: "one decimal is tenths of a dollar", raw: "0.5", want: 50},
		{name: "one decimal pads without rounding", raw: "12.3", want: 1230},
		{name: "two decimals", raw: "12.34", want: 1234},
		{name: "trailing decimal point is zero cents", raw: "1.", want: 100},
		{name: "leading zeros", raw: "00.50", want: 50},
		{name: "explicit plus", raw: "+1.5", want: 150},
		{name: "max int64 cents", raw: "92233720368547758.07", want: math.MaxInt64},
		{name: "empty", raw: "", wantErr: true},
		{name: "dollar only", raw: "$", wantErr: true},
		{name: "words", raw: "x", wantErr: true},
		{name: "negative", raw: "-1", wantErr: true},
		{name: "negative zero", raw: "-0", wantErr: true},
		{name: "negative zero dollars with cents", raw: "-0.50", wantErr: true},
		{name: "negative tenths", raw: "-0.5", wantErr: true},
		{name: "third decimal is not rounded", raw: "1.234", wantErr: true},
		{name: "third decimal half is not rounded", raw: "1.235", wantErr: true},
		{name: "two dots", raw: "1.2.3", wantErr: true},
		{name: "leading dot", raw: ".50", wantErr: true},
		{name: "signed cents", raw: "12.+5", wantErr: true},
		{name: "negative zero cents", raw: "12.-0", wantErr: true},
		{name: "one cent past max", raw: "92233720368547758.08", wantErr: true},
		{name: "whole dollars past max", raw: "92233720368547759", wantErr: true},
		{name: "does not fit", raw: "999999999999999999", wantErr: true},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			got, err := ParseCents(test.raw)
			if test.wantErr {
				if !errors.Is(err, ErrInvalidCost) || got != 0 {
					t.Fatalf("ParseCents(%q)=%d,%v want 0, ErrInvalidCost", test.raw, got, err)
				}
				return
			}
			if err != nil || got != test.want {
				t.Fatalf("ParseCents(%q)=%d,%v want %d", test.raw, got, err, test.want)
			}
		})
	}
}

func TestAddCents(t *testing.T) {
	tests := []struct {
		name string
		a, b int64
		want int64
	}{
		{name: "both zero", a: 0, b: 0, want: 0},
		{name: "add to zero", a: 0, b: 5, want: 5},
		{name: "add zero", a: 5, b: 0, want: 5},
		{name: "ordinary sum", a: 2, b: 3, want: 5},
		{name: "max plus zero", a: math.MaxInt64, b: 0, want: math.MaxInt64},
		{name: "zero plus max", a: 0, b: math.MaxInt64, want: math.MaxInt64},
		{name: "one below max plus one", a: math.MaxInt64 - 1, b: 1, want: math.MaxInt64},
		{name: "one below max plus two", a: math.MaxInt64 - 1, b: 2, want: math.MaxInt64},
		{name: "max plus one", a: math.MaxInt64, b: 1, want: math.MaxInt64},
		{name: "one plus max", a: 1, b: math.MaxInt64, want: math.MaxInt64},
		{name: "half plus half plus leftover", a: math.MaxInt64 / 2, b: math.MaxInt64/2 + 1, want: math.MaxInt64},
		{name: "negative second argument", a: 5, b: -3, want: 2},
		{name: "negative first argument", a: -1, b: 5, want: 4},
		{name: "negative first plus max", a: -1, b: math.MaxInt64, want: math.MaxInt64 - 1},
		{name: "two negatives", a: -40, b: -2, want: -42},
		{name: "min plus negative one", a: math.MinInt64, b: -1, want: math.MinInt64},
		{name: "negative one plus min", a: -1, b: math.MinInt64, want: math.MinInt64},
	}
	for _, test := range tests {
		t.Run(test.name, func(t *testing.T) {
			if got := AddCents(test.a, test.b); got != test.want {
				t.Fatalf("AddCents(%d, %d)=%d want %d", test.a, test.b, got, test.want)
			}
		})
	}
}
