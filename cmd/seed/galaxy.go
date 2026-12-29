package main

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"math"

	"github.com/jackc/pgx/v5"
)

// The spiral shape, repeated from the server (server/internal/galaxy), which owns
// it: this module must not import server code, but sector centres have to lie on the
// arms the server describes to clients. Change both together.
const (
	galaxyRadius   = 5_000_000_000
	galaxyArmCount = 5
	galaxyTwist    = 4.0
	galaxyRotation = 0.0
)

// centreGrid rounds sector centres to whole millions. That is nothing at galaxy
// scale, and it keeps positions within a sector readable.
const centreGrid = 1_000_000

// gateDistance is how far a gate sits from its sector's centre, in the direction of
// the sector it leads to: about six minutes' flight, close to where things happen
// (docs/world.md "Scale").
const gateDistance = 60_000

// sectorSpec places a sector on a spiral arm: t runs from the galactic centre (0)
// to the rim (1).
type sectorSpec struct {
	name   string
	arm    int
	t      float64
	danger int
}

// armPoint is the formula from protocol/proto/starraid/v1/map.proto (GalaxyShape).
func armPoint(arm int, t float64) (x, y float64) {
	angle := galaxyRotation + 2*math.Pi*float64(arm)/galaxyArmCount + galaxyTwist*t
	return math.Cos(angle) * t * galaxyRadius, math.Sin(angle) * t * galaxyRadius
}

func (s sectorSpec) x() int64 { x, _ := armPoint(s.arm, s.t); return toGrid(x) }
func (s sectorSpec) y() int64 { _, y := armPoint(s.arm, s.t); return toGrid(y) }

func toGrid(v float64) int64 { return int64(math.Round(v/centreGrid)) * centreGrid }

// sectors is the seeded galaxy (PLACEHOLDER names, no factions). The first entry is
// the starting sector and must stay first: the server starts the world in the sector
// with the lowest id. The steps in t put neighbours about 100,000,000 units apart.
// Danger rises one step per jump away from the start; the galactic centre is the
// dangerous end, so the chain gets worse inwards.
var sectors = []sectorSpec{
	{name: "Starting Area", arm: 0, t: 0.8500, danger: 0},
	{name: "Sector 2", arm: 0, t: 0.8443, danger: 1},
	{name: "Sector 3", arm: 0, t: 0.8386, danger: 2},
	{name: "Sector 4", arm: 0, t: 0.8329, danger: 3},
	{name: "Sector 5", arm: 0, t: 0.8272, danger: 4},
	{name: "Sector 6", arm: 0, t: 0.8215, danger: 5},
	{name: "Sector 7", arm: 0, t: 0.8158, danger: 6},
	{name: "Sector 8", arm: 0, t: 0.8557, danger: 1}, // the other way, towards the rim
	{name: "Sector 9", arm: 1, t: 0.5200, danger: 4}, // the next arm inwards
	{name: "Sector 10", arm: 1, t: 0.5115, danger: 5},
}

// gates links sectors by name. Neighbours only, except for the one rare long-distance
// gate that crosses to the next arm.
var gates = [][2]string{
	{"Starting Area", "Sector 2"},
	{"Sector 2", "Sector 3"},
	{"Sector 3", "Sector 4"},
	{"Sector 4", "Sector 5"},
	{"Sector 5", "Sector 6"},
	{"Sector 6", "Sector 7"},
	{"Starting Area", "Sector 8"},
	{"Sector 4", "Sector 9"}, // long-distance
	{"Sector 9", "Sector 10"},
}

// featureSpec is a place on the galaxy map; x, y are relative to its sector's centre.
type featureSpec struct {
	sector   string
	kind     string
	name     string
	x, y     int64
	radius   int64
	richness int
	common   bool // false = unlisted, has to be discovered
}

// features gives the map its content (PLACEHOLDER). Those in the starting sector
// match real objects of the scene; the other sectors are not simulated yet, so
// theirs exist on the map only. Fields get richer as safety fades (docs/survival.md).
var features = []featureSpec{
	{sector: "Starting Area", kind: "station", name: "Waystation", x: -1200, y: -1400, common: true},
	{sector: "Starting Area", kind: "asteroid_field", name: "Waystation Field", x: 2500, y: -500, radius: 8000, richness: 6, common: true},
	{sector: "Starting Area", kind: "asteroid_field", name: "Unlisted Field 1", x: -18000, y: 24000, radius: 5000, richness: 8},

	{sector: "Sector 2", kind: "station", name: "Station 2", x: 12000, y: -9000, common: true},
	{sector: "Sector 2", kind: "asteroid_field", name: "Field 2", x: -30000, y: 15000, radius: 10000, richness: 6, common: true},
	{sector: "Sector 4", kind: "station", name: "Station 4", x: -10000, y: 14000, common: true},
	{sector: "Sector 4", kind: "asteroid_field", name: "Field 4", x: 40000, y: 25000, radius: 15000, richness: 7, common: true},
	{sector: "Sector 5", kind: "asteroid_field", name: "Unlisted Field 2", x: 35000, y: -50000, radius: 8000, richness: 9},
	{sector: "Sector 7", kind: "asteroid_field", name: "Field 7", x: -45000, y: -20000, radius: 25000, richness: 9, common: true},
	{sector: "Sector 8", kind: "asteroid_field", name: "Field 8", x: 25000, y: 30000, radius: 12000, richness: 6, common: true},
	{sector: "Sector 9", kind: "station", name: "Station 9", x: 9000, y: 11000, common: true},
	{sector: "Sector 10", kind: "asteroid_field", name: "Field 10", x: -20000, y: 40000, radius: 20000, richness: 8, common: true},
}

func sectorByName(name string) (sectorSpec, bool) {
	for _, s := range sectors {
		if s.name == name {
			return s, true
		}
	}
	return sectorSpec{}, false
}

// gateEnd is where the gate from one sector to another stands within the first.
func gateEnd(from, to sectorSpec) (x, y int64) {
	dx, dy := float64(to.x()-from.x()), float64(to.y()-from.y())
	d := math.Hypot(dx, dy)
	return from.x() + int64(math.Round(dx/d*gateDistance)), from.y() + int64(math.Round(dy/d*gateDistance))
}

// seedGalaxy writes sectors, gates and features and returns the sector ids by name.
// Existing rows are updated rather than replaced: what a character has learned will
// refer to them by id. Rows the seed does not know are left alone.
func seedGalaxy(ctx context.Context, tx pgx.Tx) (map[string]int64, error) {
	ids := make(map[string]int64, len(sectors))
	for _, s := range sectors {
		id, err := upsert(ctx, tx,
			`SELECT id FROM sectors WHERE name = $1 ORDER BY id LIMIT 1`, []any{s.name},
			`UPDATE sectors SET name = $2, x = $3, y = $4, danger = $5, common_knowledge = TRUE WHERE id = $1`,
			`INSERT INTO sectors (name, x, y, danger, common_knowledge) VALUES ($1, $2, $3, $4, TRUE) RETURNING id`,
			s.name, s.x(), s.y(), s.danger)
		if err != nil {
			return nil, fmt.Errorf("sector %q: %w", s.name, err)
		}
		ids[s.name] = id
	}

	for _, g := range gates {
		a, okA := sectorByName(g[0])
		b, okB := sectorByName(g[1])
		if !okA || !okB {
			return nil, fmt.Errorf("gate %v: unknown sector", g)
		}
		ax, ay := gateEnd(a, b)
		bx, by := gateEnd(b, a)
		if _, err := upsert(ctx, tx,
			`SELECT id FROM jump_gates WHERE sector_a_id = $1 AND sector_b_id = $2 ORDER BY id LIMIT 1`,
			[]any{ids[a.name], ids[b.name]},
			`UPDATE jump_gates SET sector_a_id = $2, sector_b_id = $3, a_x = $4, a_y = $5, b_x = $6, b_y = $7 WHERE id = $1`,
			`INSERT INTO jump_gates (sector_a_id, sector_b_id, a_x, a_y, b_x, b_y) VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
			ids[a.name], ids[b.name], ax, ay, bx, by,
		); err != nil {
			return nil, fmt.Errorf("gate %v: %w", g, err)
		}
	}

	for _, f := range features {
		s, ok := sectorByName(f.sector)
		if !ok {
			return nil, fmt.Errorf("feature %q: unknown sector %q", f.name, f.sector)
		}
		if _, err := upsert(ctx, tx,
			`SELECT id FROM map_features WHERE sector_id = $1 AND name = $2 ORDER BY id LIMIT 1`,
			[]any{ids[s.name], f.name},
			`UPDATE map_features SET sector_id = $2, kind = $3, name = $4, x = $5, y = $6, radius = $7, richness = $8, common_knowledge = $9 WHERE id = $1`,
			`INSERT INTO map_features (sector_id, kind, name, x, y, radius, richness, common_knowledge) VALUES ($1, $2, $3, $4, $5, $6, $7, $8) RETURNING id`,
			ids[s.name], f.kind, f.name, s.x()+f.x, s.y()+f.y, f.radius, f.richness, f.common,
		); err != nil {
			return nil, fmt.Errorf("feature %q: %w", f.name, err)
		}
	}

	var lowest int64
	if err := tx.QueryRow(ctx, `SELECT min(id) FROM sectors`).Scan(&lowest); err != nil {
		return nil, fmt.Errorf("lowest sector id: %w", err)
	}
	if start := ids[sectors[0].name]; lowest != start {
		slog.Warn("the starting sector does not have the lowest id; the server will start the world elsewhere",
			"starting_sector_id", start, "lowest_id", lowest)
	}
	return ids, nil
}

// upsert finds a row by its natural key (the tables have no unique constraint on
// one) and updates it, or inserts it. update takes the row id as $1 followed by
// values; insert takes just values.
func upsert(ctx context.Context, tx pgx.Tx, find string, key []any, update, insert string, values ...any) (int64, error) {
	var id int64
	err := tx.QueryRow(ctx, find, key...).Scan(&id)
	if errors.Is(err, pgx.ErrNoRows) {
		if err := tx.QueryRow(ctx, insert, values...).Scan(&id); err != nil {
			return 0, fmt.Errorf("insert: %w", err)
		}
		return id, nil
	}
	if err != nil {
		return 0, fmt.Errorf("lookup: %w", err)
	}
	if _, err := tx.Exec(ctx, update, append([]any{id}, values...)...); err != nil {
		return 0, fmt.Errorf("update: %w", err)
	}
	return id, nil
}
