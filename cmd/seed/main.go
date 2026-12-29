// Command seed authors the starting world into PostgreSQL (see docs/admin.md,
// docs/database.md). It is the "admin → DB (authored content)" path: it reads the
// catalog the server synced (object_class / module_types / item_types) and writes
// fat INSTANCES composed from it — picking a class, then referencing modules into
// slots and items into cargo. It never invents a class/module/item; the catalog
// is the contract. The class says what FITS, the seed authors what is FITTED.
//
// It also authors the galaxy's geography: sectors, jump gates and map features (see
// galaxy.go).
//
// Idempotent: re-running replaces the objects the seed itself authored in the
// starting sector (cascading to their modules/cargo) with the same scene — a varied
// starting area (player skiff + mixed NPC ships + a station + asteroids) — and
// updates the geography in place, so its ids stay stable. Anything else in the
// database is left alone.
package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"

	"github.com/jackc/pgx/v5"
	"golang.org/x/crypto/bcrypt"
)

const (
	testEmail     = "test@example.org"
	testPassword  = "1234"
	characterName = "Test Pilot"
)

// The fittings of the scene, one kind of ship each. validate checks them against the
// catalog: slots, sizes, power and hold.
var (
	// The player starts with ordinary modules, a little spare power and an empty slot.
	playerModules = []string{"gen_hydrogen_basic", "shield_basic", "thruster_ion", "turret_basic", "sensor_basic"}
	laserModules  = []string{"gen_hydrogen_basic", "gen_hydrogen_basic", "shield_basic", "sprint_thruster_common_n", "laser_common_n", "sensor_basic"}
	// Missiles are for large targets at a distance, so this one has a better sensor.
	missileModules = []string{"gen_hydrogen_basic", "gen_hydrogen_basic", "fast_shield_common_n", "thruster_ion", "missile_launcher_common_n", "sensor_advanced_n"}
	// Heavy, slow and without a shield.
	armouredModules = []string{"gen_hydrogen_basic", "thruster_ion", "armour_plates_advanced_n", "armour_plates_common_n", "cannon_advanced_n", "sensor_basic"}
	// Unarmed, and its scan results are false: the decoy is a rare module.
	decoyModules = []string{"gen_hydrogen_basic", "shield_basic", "thruster_ion", "cargo_bay_common_b", "jammer_decoy"}
	// Hard to detect and hard to beat.
	guardModules = []string{"nuclear_reactor_common_b", "shield_generator_common_b", "ion_thruster_common_h", "armour_plates_rare_b", "battery_common_n",
		"jammer_basic", "sensor_basic", "laser_rare_n", "turret_basic"}
)

// cargoSpec is one cargo stack to place in an instance's base hold.
type cargoSpec struct {
	item string
	qty  int64
}

// placement is one object in the starting scene: a class, a name, an optional
// owner (nil = NPC/structure/asteroid), a position relative to the starting sector's
// centre, and its authored fitting.
type placement struct {
	class   string
	name    string
	owned   bool // true → owned by the test character (the player ship)
	x, y    int64
	modules []string
	cargo   []cargoSpec
	spares  []cargoSpec // spare modules in the hold, by module key
}

// scene is the varied starting area: the player's skiff at the sector's centre,
// mixed NPC ships, a station, and several asteroids spread around it. The asteroids
// lie inside the start sector's two asteroid fields (see galaxy.go), so the galaxy
// map tells the truth about them; the last three are the unlisted field.
var scene = []placement{
	{class: "skiff", name: "Test Pilot's Ship", owned: true, x: 0, y: 0,
		modules: playerModules, cargo: []cargoSpec{{"hydrogen", 100}, {"ammunition", 120}}},
	{class: "corvette", name: "Marauder", x: 6000, y: 0,
		modules: laserModules, cargo: []cargoSpec{{"hydrogen", 120}}},
	{class: "corvette", name: "Kestrel", x: -2000, y: 8500,
		modules: missileModules, cargo: []cargoSpec{{"hydrogen", 40}, {"missiles", 20}}},
	{class: "corvette", name: "Granite", x: 9000, y: 5000,
		modules: armouredModules, cargo: []cargoSpec{{"hydrogen", 40}, {"ammunition", 150}}},
	{class: "hauler", name: "Drifter", x: 0, y: 6000,
		modules: decoyModules, cargo: []cargoSpec{{"hydrogen", 500}, {"iron_ore", 1000}}, spares: []cargoSpec{{"battery_common_n", 2}}},
	{class: "cruiser", name: "Sentinel", x: -6000, y: -6000,
		modules: guardModules, cargo: []cargoSpec{{"hydrogen", 300}, {"ammunition", 300}}},
	// Close enough to the start for the player to refit at once.
	{class: "station", name: "Waystation", x: -1200, y: -1400,
		modules: []string{"gen_hydrogen_basic", "shield_basic"}, cargo: []cargoSpec{{"hydrogen", 2000}}},
	{class: "asteroid", name: "Asteroid Alpha", x: 3000, y: -3000,
		cargo: []cargoSpec{{"iron_ore", 5000}, {"ice", 2000}}},
	{class: "asteroid", name: "Asteroid Beta", x: -4000, y: 2000,
		cargo: []cargoSpec{{"iron_ore", 3000}}},
	{class: "asteroid", name: "Asteroid Gamma", x: 9000, y: -2000,
		cargo: []cargoSpec{{"ice", 4000}}},
	{class: "asteroid", name: "Asteroid Delta", x: -18500, y: 24500,
		cargo: []cargoSpec{{"iron_ore", 9000}}},
	{class: "asteroid", name: "Asteroid Epsilon", x: -16000, y: 23000,
		cargo: []cargoSpec{{"iron_ore", 7000}, {"ice", 3000}}},
	{class: "asteroid", name: "Asteroid Zeta", x: -20000, y: 22500,
		cargo: []cargoSpec{{"ice", 8000}}},
}

func main() {
	if err := run(); err != nil {
		slog.Error("seed failed", "err", err)
		os.Exit(1)
	}
}

func run() error {
	dsn := envOr("DATABASE_URL", "postgres://starraid:starraid@localhost:5432/starraid?sslmode=disable")

	ctx := context.Background()
	conn, err := pgx.Connect(ctx, dsn)
	if err != nil {
		return fmt.Errorf("connect: %w", err)
	}
	defer conn.Close(ctx)

	tx, err := conn.Begin(ctx)
	if err != nil {
		return fmt.Errorf("begin: %w", err)
	}
	defer tx.Rollback(ctx) //nolint:errcheck // no-op after a successful Commit

	// Geography — sectors (the starting one first), gates and map features.
	sectorIDs, err := seedGalaxy(ctx, tx)
	if err != nil {
		return err
	}
	start := sectors[0]
	sectorID := sectorIDs[start.name]

	// Account — upsert by the unique email so the hash/status stay re-runnable.
	hash, err := bcrypt.GenerateFromPassword([]byte(testPassword), bcrypt.DefaultCost)
	if err != nil {
		return fmt.Errorf("hash password: %w", err)
	}
	var accountID int64
	if err = tx.QueryRow(ctx,
		`INSERT INTO accounts (email, password_hash, status) VALUES ($1, $2, 'active')
		   ON CONFLICT (email) DO UPDATE SET password_hash = EXCLUDED.password_hash,
		                                     status = EXCLUDED.status
		 RETURNING id`, testEmail, string(hash),
	).Scan(&accountID); err != nil {
		return fmt.Errorf("upsert account: %w", err)
	}

	// Character — ensure exactly one for the account (no unique constraint, so
	// guard on name).
	var characterID int64
	err = tx.QueryRow(ctx,
		`SELECT id FROM characters WHERE account_id = $1 AND name = $2`, accountID, characterName,
	).Scan(&characterID)
	if errors.Is(err, pgx.ErrNoRows) {
		if err = tx.QueryRow(ctx,
			`INSERT INTO characters (account_id, name) VALUES ($1, $2) RETURNING id`,
			accountID, characterName,
		).Scan(&characterID); err != nil {
			return fmt.Errorf("insert character: %w", err)
		}
	} else if err != nil {
		return fmt.Errorf("lookup character: %w", err)
	}

	// Read the catalog the server synced — the admin's contract. It learns which
	// classes/modules/items exist from the DB, never from the server's Go code.
	cat, err := loadCatalog(ctx, tx)
	if err != nil {
		return err
	}

	// Objects — delete what an earlier seed authored in the starting sector
	// (cascades to object_modules, object_items and object_stored_modules), then author the scene fresh so
	// re-seeding is deterministic. Seed-owned means: the test character's ships, and
	// unowned objects with a name from the scene. Other players' ships and objects
	// added by hand survive.
	names := make([]string, len(scene))
	for i, p := range scene {
		names[i] = p.name
	}
	if _, err = tx.Exec(ctx,
		`DELETE FROM objects
		  WHERE sector_id = $1
		    AND (owner_character_id = $2 OR (owner_character_id IS NULL AND name = ANY($3)))`,
		sectorID, characterID, names,
	); err != nil {
		return fmt.Errorf("clear seeded objects: %w", err)
	}

	objectIDs := make([]int64, 0, len(scene))
	for _, p := range scene {
		var owner *int64
		if p.owned {
			owner = &characterID
		}
		p.x, p.y = start.x()+p.x, start.y()+p.y // scene offsets → galaxy coordinates
		id, err := cat.fit(ctx, tx, sectorID, owner, p)
		if err != nil {
			return fmt.Errorf("fit %q (%s): %w", p.name, p.class, err)
		}
		objectIDs = append(objectIDs, id)
	}

	if err = tx.Commit(ctx); err != nil {
		return fmt.Errorf("commit: %w", err)
	}

	slog.Info("seeded starting world",
		"sectors", len(sectors),
		"gates", len(gates),
		"features", len(features),
		"sector_id", sectorID,
		"sector_x", start.x(),
		"sector_y", start.y(),
		"account_id", accountID,
		"character_id", characterID,
		"objects", len(objectIDs),
		"object_ids", objectIDs,
	)
	return nil
}

// catalog is what the seed composes instances from, by key: read from the tables the
// server synced.
type catalog struct {
	classes map[string]classRef
	modules map[string]moduleRef
	items   map[string]itemRef
}

type classRef struct {
	id     int
	kind   string
	volume int64
	slots  []slotSpec
}

// slotSpec is a group of equal slots, as in object_class.slots.
type slotSpec struct {
	Kind  string `json:"kind"`
	Size  string `json:"size"`
	Count int    `json:"count"`
}

type moduleRef struct {
	id             int
	slotKind, size string
	volume         int64
	params         moduleParams
}

// moduleParams are the behaviour parameters a fitting has to respect.
type moduleParams struct {
	PowerOutput float64 `json:"power_output"`
	PowerDraw   float64 `json:"power_draw"`
	CargoVolume int64   `json:"cargo_volume"`
}

type itemRef struct {
	id     int
	volume int64
}

func loadCatalog(ctx context.Context, tx pgx.Tx) (*catalog, error) {
	c := &catalog{classes: map[string]classRef{}, modules: map[string]moduleRef{}, items: map[string]itemRef{}}

	rows, err := tx.Query(ctx, `SELECT key, id, kind, base_cargo_volume, slots FROM object_class`)
	if err != nil {
		return nil, fmt.Errorf("load classes: %w", err)
	}
	var key string
	var class classRef
	var slots []byte
	if _, err := pgx.ForEachRow(rows, []any{&key, &class.id, &class.kind, &class.volume, &slots}, func() error {
		class.slots = nil // not shared with the class before
		if err := json.Unmarshal(slots, &class.slots); err != nil {
			return fmt.Errorf("slots of %s: %w", key, err)
		}
		c.classes[key] = class
		return nil
	}); err != nil {
		return nil, fmt.Errorf("load classes: %w", err)
	}

	rows, err = tx.Query(ctx, `SELECT key, id, slot_kind, size_class, volume, params FROM module_types`)
	if err != nil {
		return nil, fmt.Errorf("load modules (is the database migrated? `just migrate` in server): %w", err)
	}
	var module moduleRef
	var params []byte
	if _, err := pgx.ForEachRow(rows, []any{&key, &module.id, &module.slotKind, &module.size, &module.volume, &params}, func() error {
		module.params = moduleParams{}
		if err := json.Unmarshal(params, &module.params); err != nil {
			return fmt.Errorf("parameters of %s: %w", key, err)
		}
		c.modules[key] = module
		return nil
	}); err != nil {
		return nil, fmt.Errorf("load modules: %w", err)
	}

	rows, err = tx.Query(ctx, `SELECT key, id, volume FROM item_types`)
	if err != nil {
		return nil, fmt.Errorf("load items: %w", err)
	}
	var item itemRef
	if _, err := pgx.ForEachRow(rows, []any{&key, &item.id, &item.volume}, func() error {
		c.items[key] = item
		return nil
	}); err != nil {
		return nil, fmt.Errorf("load items: %w", err)
	}

	if len(c.classes) == 0 || len(c.modules) == 0 || len(c.items) == 0 {
		return nil, errors.New("catalog is empty — run the server migrations + catalog sync first (`just migrate`)")
	}
	return c, nil
}

// slotSizes orders the size classes: a module fits a slot of its size or a larger one.
const slotSizes = "SNBHM"

// validate checks a fitting by the rules a player has to follow (docs/modules.md): every
// module in a slot of its kind and large enough, enough power for all of them, and a hold
// that is not overfull. The server would not refuse a broken one, it would just let the
// ship drift without power.
func (c *catalog) validate(p placement) error {
	class, ok := c.classes[p.class]
	if !ok {
		return fmt.Errorf("unknown class %q", p.class)
	}
	slots := map[string][]string{}
	for _, s := range class.slots {
		for range s.Count {
			slots[s.Kind] = append(slots[s.Kind], s.Size)
		}
	}
	used := map[string]int{}
	power, room := 0.0, class.volume
	for _, key := range p.modules {
		m, ok := c.modules[key]
		if !ok {
			return fmt.Errorf("unknown module %q", key)
		}
		i := used[m.slotKind]
		used[m.slotKind]++
		if i >= len(slots[m.slotKind]) {
			return fmt.Errorf("no %s slot left for %q", m.slotKind, key)
		}
		if size := slots[m.slotKind][i]; strings.Index(slotSizes, m.size) > strings.Index(slotSizes, size) {
			return fmt.Errorf("%q has size %s, %s slot %d only %s", key, m.size, m.slotKind, i, size)
		}
		power += m.params.PowerOutput - m.params.PowerDraw
		room += m.params.CargoVolume
	}
	if power < 0 {
		return fmt.Errorf("%v power missing", -power)
	}
	for _, stack := range p.cargo {
		it, ok := c.items[stack.item]
		if !ok || stack.qty <= 0 {
			return fmt.Errorf("cargo %+v: unknown item or no quantity", stack)
		}
		room -= it.volume * stack.qty
	}
	for _, stack := range p.spares {
		m, ok := c.modules[stack.item]
		if !ok || stack.qty <= 0 {
			return fmt.Errorf("spare modules %+v: unknown module or no quantity", stack)
		}
		room -= m.volume * stack.qty
	}
	// What an asteroid consists of does not have to fit into a hold.
	if room < 0 && class.kind != "object" {
		return fmt.Errorf("the hold is overfull by %d", -room)
	}
	return nil
}

// fit inserts one object instance and authors its fitting, after validate has accepted
// it: each module into the next free slot of its kind, each cargo stack into the base hold
// (module_id NULL). health/shield/armour are left NULL: the server stamps them from the
// derived attributes on load.
func (c *catalog) fit(ctx context.Context, tx pgx.Tx, sectorID int64, owner *int64, p placement) (int64, error) {
	if err := c.validate(p); err != nil {
		return 0, err
	}
	var objID int64
	if err := tx.QueryRow(ctx,
		`INSERT INTO objects (object_class_id, owner_character_id, sector_id, name, x, y)
		 VALUES ($1, $2, $3, $4, $5, $6) RETURNING id`,
		c.classes[p.class].id, owner, sectorID, p.name, p.x, p.y,
	).Scan(&objID); err != nil {
		return 0, fmt.Errorf("insert object: %w", err)
	}

	slotIndex := map[string]int{} // next free slot index per slot kind
	for _, mk := range p.modules {
		m := c.modules[mk]
		idx := slotIndex[m.slotKind]
		slotIndex[m.slotKind]++
		if _, err := tx.Exec(ctx,
			`INSERT INTO object_modules (object_id, module_type_id, slot_kind, slot_index)
			 VALUES ($1, $2, $3, $4)`,
			objID, m.id, m.slotKind, idx,
		); err != nil {
			return 0, fmt.Errorf("insert module %q: %w", mk, err)
		}
	}

	for _, cs := range p.cargo {
		if _, err := tx.Exec(ctx,
			`INSERT INTO object_items (object_id, module_id, item_type_id, quantity)
			 VALUES ($1, NULL, $2, $3)`,
			objID, c.items[cs.item].id, cs.qty,
		); err != nil {
			return 0, fmt.Errorf("insert cargo %q: %w", cs.item, err)
		}
	}
	for _, cs := range p.spares {
		if _, err := tx.Exec(ctx,
			`INSERT INTO object_stored_modules (object_id, module_type_id, quantity) VALUES ($1, $2, $3)`,
			objID, c.modules[cs.item].id, cs.qty,
		); err != nil {
			return 0, fmt.Errorf("insert spare module %q: %w", cs.item, err)
		}
	}
	return objID, nil
}

func envOr(key, def string) string {
	if v := os.Getenv(key); v != "" {
		return v
	}
	return def
}
