package main

import (
	"database/sql"
	"errors"
	"fmt"
	"os"
	"sort"
	"strings"

	_ "modernc.org/sqlite"
)

// Options describe one merge: several SEO databases at the same migration
// version become one database a global install can boot from.
type Options struct {
	// Sources are SQLite files. The first is the base: its ids are kept.
	Sources []string
	// Output must not exist yet.
	Output string
	// ProjectMap renames project ids (old -> new), e.g. to replay prod data
	// under local test projects. Unmapped ids are kept.
	ProjectMap map[string]string
}

// TableReport counts one table's rows.
type TableReport struct {
	Table   string
	Sources []int64 // rows per source, in Sources order
	Output  int64
	Reused  int64 // source rows matched to an existing output row (locations)
	Dropped int64 // source rows whose required parent was missing in the source
}

type Report struct {
	Migrations []string
	Projects   map[string]string // project id -> source file
	Tables     []TableReport
}

type column struct {
	name     string
	declType string
	notNull  bool
	pk       bool
}

// rawSelect reads a column exactly as stored. The driver turns DATE/TIME
// columns into time.Time, and writing that back changes the stored text
// into a form SQLite's date functions cannot parse.
func (c column) rawSelect() string {
	t := strings.ToUpper(c.declType)
	if strings.Contains(t, "TIME") || strings.Contains(t, "DATE") {
		return `CAST("` + c.name + `" AS TEXT)`
	}
	return `"` + c.name + `"`
}

type foreignKey struct {
	from, table string
}

type tableInfo struct {
	name    string
	columns []column
	fks     []foreignKey
	intPK   string // single INTEGER primary key column, "" if none
}

// naturalKeys tables are catalogs shared between installs: rows are matched
// on these columns instead of copied.
var naturalKeys = map[string][]string{
	"seo_locations": {"provider", "search_engine", "location_code", "language_code"},
}

func Merge(opts Options) (*Report, error) {
	if len(opts.Sources) < 1 {
		return nil, errors.New("at least one source required")
	}
	if _, err := os.Stat(opts.Output); err == nil {
		return nil, fmt.Errorf("output %s already exists", opts.Output)
	}
	report := &Report{Projects: map[string]string{}}

	var migrations []string
	for i, src := range opts.Sources {
		db, err := openReadOnly(src)
		if err != nil {
			return nil, err
		}
		m, err := appliedMigrations(db)
		if err != nil {
			db.Close()
			return nil, fmt.Errorf("%s: %w", src, err)
		}
		if i == 0 {
			migrations = m
		} else if strings.Join(m, ",") != strings.Join(migrations, ",") {
			db.Close()
			return nil, fmt.Errorf("%s is at migrations %v, base is at %v: upgrade all sources to the same version first", src, m, migrations)
		}
		projects, err := projectIDs(db)
		db.Close()
		if err != nil {
			return nil, fmt.Errorf("%s: %w", src, err)
		}
		for _, p := range projects {
			if other, ok := report.Projects[p]; ok {
				return nil, fmt.Errorf("project %s appears in both %s and %s", p, other, src)
			}
			report.Projects[p] = src
		}
	}
	report.Migrations = migrations
	mapped := map[string]string{}
	for p := range report.Projects {
		n := p
		if v, ok := opts.ProjectMap[p]; ok {
			n = v
		}
		if prev, ok := mapped[n]; ok {
			return nil, fmt.Errorf("projects %s and %s would both become %s", prev, p, n)
		}
		mapped[n] = p
	}

	base, err := openReadOnly(opts.Sources[0])
	if err != nil {
		return nil, err
	}
	_, err = base.Exec(`VACUUM INTO ?`, opts.Output)
	base.Close()
	if err != nil {
		return nil, fmt.Errorf("copy base: %w", err)
	}

	out, err := sql.Open("sqlite", "file:"+opts.Output+"?_pragma=foreign_keys(0)")
	if err != nil {
		return nil, err
	}
	defer out.Close()
	out.SetMaxOpenConns(1)

	tables, err := loadSchema(out)
	if err != nil {
		return nil, err
	}
	order, err := topoOrder(tables)
	if err != nil {
		return nil, err
	}
	counts := map[string]*TableReport{}
	for _, t := range order {
		counts[t] = &TableReport{Table: t, Sources: make([]int64, len(opts.Sources))}
		var n int64
		if err := out.QueryRow(`SELECT COUNT(*) FROM "` + t + `"`).Scan(&n); err != nil {
			return nil, err
		}
		counts[t].Sources[0] = n
	}

	tx, err := out.Begin()
	if err != nil {
		return nil, err
	}
	defer tx.Rollback()
	if err := remapProjects(tx, tables, opts.ProjectMap); err != nil {
		return nil, err
	}
	for i, src := range opts.Sources[1:] {
		if err := mergeSource(tx, tables, order, src, i+1, opts.ProjectMap, counts); err != nil {
			return nil, fmt.Errorf("merge %s: %w", src, err)
		}
	}
	if err := tx.Commit(); err != nil {
		return nil, err
	}

	if err := verify(out); err != nil {
		return nil, err
	}
	for _, t := range order {
		if err := out.QueryRow(`SELECT COUNT(*) FROM "` + t + `"`).Scan(&counts[t].Output); err != nil {
			return nil, err
		}
		var want int64
		for _, n := range counts[t].Sources {
			want += n
		}
		want -= counts[t].Reused + counts[t].Dropped
		if counts[t].Output != want {
			return nil, fmt.Errorf("%s: output has %d rows, sources add up to %d", t, counts[t].Output, want)
		}
		report.Tables = append(report.Tables, *counts[t])
	}
	return report, nil
}

func openReadOnly(path string) (*sql.DB, error) {
	if _, err := os.Stat(path); err != nil {
		return nil, err
	}
	db, err := sql.Open("sqlite", "file:"+path+"?mode=ro")
	if err != nil {
		return nil, err
	}
	db.SetMaxOpenConns(1)
	return db, db.Ping()
}

// appliedMigrations returns the migration file names recorded by the
// app-sdk runner, whatever its _migrations column is called.
func appliedMigrations(db *sql.DB) ([]string, error) {
	rows, err := db.Query(`SELECT * FROM _migrations`)
	if err != nil {
		return nil, fmt.Errorf("read _migrations: %w", err)
	}
	defer rows.Close()
	cols, _ := rows.Columns()
	var out []string
	for rows.Next() {
		vals := make([]any, len(cols))
		ptrs := make([]any, len(cols))
		for i := range vals {
			ptrs[i] = &vals[i]
		}
		if err := rows.Scan(ptrs...); err != nil {
			return nil, err
		}
		for _, v := range vals {
			s := fmt.Sprint(asString(v))
			if strings.HasSuffix(s, ".sql") {
				out = append(out, s)
			}
		}
	}
	sort.Strings(out)
	return out, rows.Err()
}

func asString(v any) any {
	if b, ok := v.([]byte); ok {
		return string(b)
	}
	return v
}

func projectIDs(db *sql.DB) ([]string, error) {
	tables, err := loadSchema(db)
	if err != nil {
		return nil, err
	}
	seen := map[string]bool{}
	for _, t := range tables {
		if !t.has("project_id") {
			continue
		}
		rows, err := db.Query(`SELECT DISTINCT project_id FROM "` + t.name + `" WHERE project_id IS NOT NULL`)
		if err != nil {
			return nil, err
		}
		for rows.Next() {
			var p string
			if err := rows.Scan(&p); err != nil {
				rows.Close()
				return nil, err
			}
			seen[p] = true
		}
		rows.Close()
	}
	out := make([]string, 0, len(seen))
	for p := range seen {
		out = append(out, p)
	}
	sort.Strings(out)
	return out, nil
}

func (t *tableInfo) has(col string) bool {
	for _, c := range t.columns {
		if c.name == col {
			return true
		}
	}
	return false
}

func loadSchema(db *sql.DB) (map[string]*tableInfo, error) {
	rows, err := db.Query(`SELECT name FROM sqlite_master WHERE type = 'table'
		AND name NOT LIKE 'sqlite_%' AND name <> '_migrations'`)
	if err != nil {
		return nil, err
	}
	var names []string
	for rows.Next() {
		var n string
		if err := rows.Scan(&n); err != nil {
			rows.Close()
			return nil, err
		}
		names = append(names, n)
	}
	rows.Close()
	tables := map[string]*tableInfo{}
	for _, n := range names {
		t := &tableInfo{name: n}
		cr, err := db.Query(`SELECT name, type, "notnull", pk FROM pragma_table_info(?)`, n)
		if err != nil {
			return nil, err
		}
		pks := 0
		pkName, pkType := "", ""
		for cr.Next() {
			var c column
			var typ string
			var notNull, pk int
			if err := cr.Scan(&c.name, &typ, &notNull, &pk); err != nil {
				cr.Close()
				return nil, err
			}
			c.notNull, c.pk, c.declType = notNull != 0, pk > 0, typ
			if c.pk {
				pks++
				pkName, pkType = c.name, strings.ToUpper(typ)
			}
			t.columns = append(t.columns, c)
		}
		cr.Close()
		if pks == 1 && pkType == "INTEGER" {
			t.intPK = pkName
		}
		fr, err := db.Query(`SELECT "from", "table" FROM pragma_foreign_key_list(?)`, n)
		if err != nil {
			return nil, err
		}
		for fr.Next() {
			var fk foreignKey
			if err := fr.Scan(&fk.from, &fk.table); err != nil {
				fr.Close()
				return nil, err
			}
			t.fks = append(t.fks, fk)
		}
		fr.Close()
		tables[n] = t
	}
	return tables, nil
}

func topoOrder(tables map[string]*tableInfo) ([]string, error) {
	var names []string
	for n := range tables {
		names = append(names, n)
	}
	sort.Strings(names)
	state := map[string]int{}
	var out []string
	var visit func(string) error
	visit = func(n string) error {
		switch state[n] {
		case 1:
			return fmt.Errorf("foreign-key cycle through %s", n)
		case 2:
			return nil
		}
		state[n] = 1
		for _, fk := range tables[n].fks {
			if fk.table == n {
				continue
			}
			if _, ok := tables[fk.table]; !ok {
				return fmt.Errorf("%s references unknown table %s", n, fk.table)
			}
			if err := visit(fk.table); err != nil {
				return err
			}
		}
		state[n] = 2
		out = append(out, n)
		return nil
	}
	for _, n := range names {
		if err := visit(n); err != nil {
			return nil, err
		}
	}
	return out, nil
}

func remapProjects(tx *sql.Tx, tables map[string]*tableInfo, projectMap map[string]string) error {
	for oldID, newID := range projectMap {
		for _, t := range tables {
			if !t.has("project_id") {
				continue
			}
			if _, err := tx.Exec(`UPDATE "`+t.name+`" SET project_id = ? WHERE project_id = ?`, newID, oldID); err != nil {
				return fmt.Errorf("rename project in %s: %w", t.name, err)
			}
		}
	}
	return nil
}

// mergeSource copies one source into the output, parents before children,
// giving every row a new id and rewriting its foreign keys.
func mergeSource(tx *sql.Tx, tables map[string]*tableInfo, order []string, path string, idx int, projectMap map[string]string, counts map[string]*TableReport) error {
	// Each source gets its own alias: SQLite cannot detach inside the
	// transaction that holds the whole merge.
	alias := fmt.Sprintf("src%d", idx)
	if _, err := tx.Exec(`ATTACH DATABASE ? AS `+alias, "file:"+path+"?mode=ro"); err != nil {
		return err
	}
	idMaps := map[string]map[int64]int64{}
	for _, name := range order {
		t := tables[name]
		idMaps[name] = map[int64]int64{}
		var srcCount int64
		if err := tx.QueryRow(`SELECT COUNT(*) FROM ` + alias + `."` + name + `"`).Scan(&srcCount); err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		counts[name].Sources[idx] = srcCount
		if srcCount == 0 {
			continue
		}
		colNames := make([]string, len(t.columns))
		for i, c := range t.columns {
			colNames[i] = c.rawSelect()
		}
		rows, err := tx.Query(`SELECT ` + strings.Join(colNames, ", ") + ` FROM ` + alias + `."` + name + `"`)
		if err != nil {
			return fmt.Errorf("%s: %w", name, err)
		}
		var all [][]any
		for rows.Next() {
			vals := make([]any, len(t.columns))
			ptrs := make([]any, len(vals))
			for i := range vals {
				ptrs[i] = &vals[i]
			}
			if err := rows.Scan(ptrs...); err != nil {
				rows.Close()
				return err
			}
			all = append(all, vals)
		}
		rows.Close()

		fkTable := map[string]string{}
		for _, fk := range t.fks {
			fkTable[fk.from] = fk.table
		}
		for _, vals := range all {
			var oldID int64
			insertCols, insertVals := []string{}, []any{}
			dropped := false
			for i, c := range t.columns {
				v := vals[i]
				if c.name == t.intPK {
					oldID = toInt(v)
					continue
				}
				if parent, ok := fkTable[c.name]; ok && v != nil {
					newID, found := idMaps[parent][toInt(v)]
					if !found && parent == name {
						newID, found = toInt(v), false
					}
					if !found {
						if c.notNull {
							dropped = true
							break
						}
						v = nil
					} else {
						v = newID
					}
				}
				if c.name == "project_id" && v != nil {
					if mapped, ok := projectMap[fmt.Sprint(asString(v))]; ok {
						v = mapped
					}
				}
				insertCols = append(insertCols, `"`+c.name+`"`)
				insertVals = append(insertVals, v)
			}
			if dropped {
				counts[name].Dropped++
				continue
			}
			if keys, ok := naturalKeys[name]; ok {
				if existing, found, err := findNatural(tx, t, keys, insertCols, insertVals); err != nil {
					return err
				} else if found {
					idMaps[name][oldID] = existing
					counts[name].Reused++
					continue
				}
			}
			placeholders := strings.TrimSuffix(strings.Repeat("?, ", len(insertVals)), ", ")
			res, err := tx.Exec(`INSERT INTO "`+name+`" (`+strings.Join(insertCols, ", ")+`) VALUES (`+placeholders+`)`, insertVals...)
			if err != nil {
				return fmt.Errorf("insert into %s (source id %d): %w", name, oldID, err)
			}
			if t.intPK != "" {
				newID, _ := res.LastInsertId()
				idMaps[name][oldID] = newID
			}
		}
	}
	return nil
}

func findNatural(tx *sql.Tx, t *tableInfo, keys, cols []string, vals []any) (int64, bool, error) {
	where, args := []string{}, []any{}
	for _, k := range keys {
		for i, c := range cols {
			if c == `"`+k+`"` {
				where = append(where, `"`+k+`" IS ?`)
				args = append(args, vals[i])
			}
		}
	}
	var id int64
	err := tx.QueryRow(`SELECT "`+t.intPK+`" FROM "`+t.name+`" WHERE `+strings.Join(where, " AND "), args...).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}
	return id, err == nil, err
}

func toInt(v any) int64 {
	switch x := v.(type) {
	case int64:
		return x
	case int:
		return int64(x)
	case float64:
		return int64(x)
	case []byte:
		var n int64
		fmt.Sscan(string(x), &n)
		return n
	case string:
		var n int64
		fmt.Sscan(x, &n)
		return n
	}
	return 0
}

func verify(db *sql.DB) error {
	rows, err := db.Query(`PRAGMA foreign_key_check`)
	if err != nil {
		return err
	}
	var problems []string
	for rows.Next() {
		var table string
		var rowid, parentIdx sql.NullInt64
		var parent string
		if err := rows.Scan(&table, &rowid, &parent, &parentIdx); err != nil {
			rows.Close()
			return err
		}
		problems = append(problems, fmt.Sprintf("%s row %d -> %s", table, rowid.Int64, parent))
	}
	rows.Close()
	var integrity string
	if err := db.QueryRow(`PRAGMA integrity_check`).Scan(&integrity); err != nil {
		return err
	}
	if integrity != "ok" {
		problems = append(problems, "integrity_check: "+integrity)
	}
	if len(problems) > 0 {
		if len(problems) > 20 {
			problems = append(problems[:20], fmt.Sprintf("... and %d more", len(problems)-20))
		}
		return fmt.Errorf("merged database failed checks:\n%s", strings.Join(problems, "\n"))
	}
	return nil
}
