package main

import (
	"math"
	"strings"
	"testing"
)

func testCatalog() *catalog {
	return &catalog{
		classes: map[string]classRef{
			"ship":     {kind: "ship", volume: 100, slots: []slotSpec{{"internal", "N", 2}, {"external", "N", 1}}},
			"cruiser":  {kind: "ship", volume: 100, slots: []slotSpec{{"internal", "H", 1}}},
			"asteroid": {kind: "object", volume: 10},
		},
		modules: map[string]moduleRef{
			"gen":     {slotKind: "internal", size: "N", params: moduleParams{PowerOutput: 100}},
			"reactor": {slotKind: "internal", size: "B", params: moduleParams{PowerOutput: 900}},
			"shield":  {slotKind: "internal", size: "N", volume: 40, params: moduleParams{PowerDraw: 60}},
			"bay":     {slotKind: "internal", size: "N", params: moduleParams{CargoVolume: 50}},
			"laser":   {slotKind: "external", size: "N", params: moduleParams{PowerDraw: 41}},
		},
		items: map[string]itemRef{"ore": {volume: 2}},
	}
}

func TestValidate(t *testing.T) {
	for _, tc := range []struct {
		name string
		p    placement
		want string // part of the error, "" = valid
	}{
		{"valid", placement{class: "ship", modules: []string{"gen", "shield"}, cargo: []cargoSpec{{"ore", 10}}, spares: []cargoSpec{{"shield", 2}}}, ""},
		{"larger slot", placement{class: "cruiser", modules: []string{"reactor"}}, ""},
		{"cargo bay", placement{class: "ship", modules: []string{"bay"}, cargo: []cargoSpec{{"ore", 75}}}, ""},
		{"asteroid", placement{class: "asteroid", cargo: []cargoSpec{{"ore", 5000}}}, ""},
		{"too large", placement{class: "ship", modules: []string{"reactor"}}, "size B"},
		{"no slot", placement{class: "ship", modules: []string{"gen", "gen", "gen"}}, "no internal slot"},
		{"no slot of the kind", placement{class: "cruiser", modules: []string{"laser"}}, "no external slot"},
		{"no power", placement{class: "ship", modules: []string{"gen", "shield", "laser"}}, "1 power missing"},
		{"overfull", placement{class: "ship", cargo: []cargoSpec{{"ore", 10}}, spares: []cargoSpec{{"shield", 3}}}, "overfull by 40"},
		{"unknown class", placement{class: "x"}, "unknown class"},
		{"unknown module", placement{class: "ship", modules: []string{"x"}}, "unknown module"},
		{"unknown item", placement{class: "ship", cargo: []cargoSpec{{"x", 1}}}, "unknown item"},
		{"unknown spare module", placement{class: "ship", spares: []cargoSpec{{"ore", 1}}}, "unknown module"},
	} {
		err := testCatalog().validate(tc.p)
		if tc.want == "" && err != nil || tc.want != "" && (err == nil || !strings.Contains(err.Error(), tc.want)) {
			t.Errorf("%s: want %q, got %v", tc.name, tc.want, err)
		}
	}
}

// TestPlayerStartsNextToTheStation: within the 2,500 units a refit needs, with some room
// to move.
func TestPlayerStartsNextToTheStation(t *testing.T) {
	for _, p := range scene {
		if d := math.Hypot(float64(p.x), float64(p.y)); p.class == "station" && d > 2000 {
			t.Errorf("%s is %.0f units from the start", p.name, d)
		}
	}
}
