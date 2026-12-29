package main

import (
	"math"
	"testing"
)

func distance(a, b sectorSpec) float64 {
	return math.Hypot(float64(a.x()-b.x()), float64(a.y()-b.y()))
}

func TestSectorCentresLieOnTheirArm(t *testing.T) {
	for _, s := range sectors {
		x, y := armPoint(s.arm, s.t)
		if d := math.Hypot(float64(s.x())-x, float64(s.y())-y); d > centreGrid {
			t.Errorf("%s is %.0f units off its arm", s.name, d)
		}
	}
}

// TestGatesFormAGradualGalaxy: neighbours are about 100M units apart, exactly one
// gate is a long-distance one, and no jump raises danger by more than one step.
func TestGatesFormAGradualGalaxy(t *testing.T) {
	long := 0
	reached := map[string]bool{sectors[0].name: true}
	for _, g := range gates {
		a, okA := sectorByName(g[0])
		b, okB := sectorByName(g[1])
		if !okA || !okB {
			t.Fatalf("gate %v names an unknown sector", g)
		}
		reached[b.name] = reached[a.name]
		if step := b.danger - a.danger; step < 0 || step > 1 {
			t.Errorf("gate %v: danger goes %d -> %d", g, a.danger, b.danger)
		}
		d := distance(a, b)
		if a.arm != b.arm {
			long++
		} else if d < 90e6 || d > 110e6 {
			t.Errorf("gate %v: neighbours are %.0f units apart", g, d)
		}
		for _, end := range [][2]sectorSpec{{a, b}, {b, a}} {
			x, y := gateEnd(end[0], end[1])
			if off := math.Hypot(float64(x-end[0].x()), float64(y-end[0].y())); math.Abs(off-gateDistance) > 2 {
				t.Errorf("gate %v: end is %.0f units from the centre of %s", g, off, end[0].name)
			}
		}
	}
	if long != 1 {
		t.Errorf("want 1 long-distance gate, got %d", long)
	}
	for _, s := range sectors {
		if !reached[s.name] {
			t.Errorf("%s cannot be reached from the start", s.name)
		}
	}
}

// TestMapMatchesScene: in the starting sector the map must not lie. The station is
// where the station object is, every asteroid lies in a field, and no field is empty.
func TestMapMatchesScene(t *testing.T) {
	filled := map[string]int{}
	for _, p := range scene {
		found := false
		for _, f := range features {
			if f.sector != sectors[0].name {
				continue
			}
			d := math.Hypot(float64(p.x-f.x), float64(p.y-f.y))
			switch {
			case p.class == "asteroid" && f.kind == "asteroid_field" && d <= float64(f.radius):
				found = true
				filled[f.name]++
			case p.class == "station" && f.kind == "station" && d == 0 && p.name == f.name:
				found = true
				filled[f.name]++
			}
		}
		if !found && (p.class == "asteroid" || p.class == "station") {
			t.Errorf("%s is not in any map feature", p.name)
		}
	}
	for _, f := range features {
		if f.sector == sectors[0].name && filled[f.name] == 0 {
			t.Errorf("map feature %s has nothing in it", f.name)
		}
	}
}
