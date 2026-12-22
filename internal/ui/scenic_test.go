package ui

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/bitofbytes-io/carma/internal/model"
	"github.com/google/uuid"
)

func TestScenicCoverSelection(t *testing.T) {
	asset := func(s string) string { return "/static/" + s + "?v=123" }
	v := model.Vehicle{ID: uuid.New(), Year: new(2027), Make: "Mercedes", Model: "E450", PhotoKey: "private.jpg"}
	photo := "/vehicles/" + v.ID.String() + "/photo"
	check := func(want string) {
		t.Helper()
		if got := coverURL(v, asset); got != want {
			t.Errorf("%s %s cover %q got %s, want %s", v.Make, v.Model, v.Cover, got, want)
		}
	}
	check(asset("scenic/e450.webp"))
	v.Make, v.Model, v.Trim = "Mercedes-Benz", "E-Class", "E 450 4MATIC"
	check(asset("scenic/e450.webp"))
	v.Year, v.Make, v.Model = new(2026), "FORD", "Ranger"
	check(asset("scenic/ranger.webp"))
	v.Cover = "photo"
	check(photo)
	v.Cover = "desert"
	check(asset("scenic/desert.webp"))
	v.Cover, v.Nickname, v.Year = "", "Ranger", new(2001)
	check(photo)
	v.PhotoKey = ""
	check(asset("scenic/forest.webp"))
	for _, key := range scenicCatalog {
		if _, err := os.Stat(filepath.Join("..", "..", "static", "scenic", key+".webp")); err != nil {
			t.Error(err)
		}
	}
}
