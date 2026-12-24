// Package engine implements the local, adapter-independent database contract.
package engine

import (
	"bytes"
	"encoding/json"
	"fmt"
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode/utf8"
)

type Record map[string]any
type Field struct {
	Name     string `json:"name"`
	Type     string `json:"type"`
	Nullable bool   `json:"nullable,omitempty"`
}
type Order struct {
	Field     string `json:"field"`
	Direction string `json:"direction,omitempty"`
}
type Index struct {
	Name   string  `json:"name"`
	Fields []Order `json:"fields"`
	Unique bool    `json:"unique,omitempty"`
}
type Collection struct {
	Name       string   `json:"name"`
	Fields     []Field  `json:"fields"`
	PrimaryKey []string `json:"primaryKey"`
	Indexes    []Index  `json:"indexes"`
	Version    int64    `json:"version"`

	ComputedCollection *ComputedCollectionDefinition `json:"computedCollection,omitempty"`
	ComputedBuild      *ComputedBuild                `json:"computedBuild,omitempty"`
	// StorageVersion is internal SQLite physical-layout metadata. It is not
	// part of the portable collection schema or cursor hash.
	StorageVersion int `json:"-"`
}
type Filter struct {
	And   []Filter `json:"and,omitempty"`
	Or    []Filter `json:"or,omitempty"`
	Field string   `json:"field,omitempty"`
	// Fields names the text fields a like_contains_ascii search joins.
	Fields []string `json:"fields,omitempty"`
	Op     string   `json:"op,omitempty"`
	Value  any      `json:"value,omitempty"`
	// Exists and NotExists test related records of another collection.
	Exists    *ExistsClause `json:"exists,omitempty"`
	NotExists *ExistsClause `json:"not_exists,omitempty"`
}
type Metric struct {
	Name  string  `json:"name"`
	Op    string  `json:"op"`
	Field string  `json:"field,omitempty"`
	Where *Filter `json:"where,omitempty"`
}
type Query struct {
	after        Record // authenticated cursor values, never accepted from JSON
	hint         string // index an exists probe seeks through
	diag         *countDiagnostics
	timing       *Timing
	examined     *int64   // adds the documents a scan read
	Where        *Filter  `json:"where,omitempty"`
	Select       []string `json:"select,omitempty"`
	OrderBy      []Order  `json:"orderBy,omitempty"`
	Limit        int      `json:"limit,omitempty"`
	Cursor       string   `json:"cursor,omitempty"`
	RequireIndex bool     `json:"requireIndex,omitempty"`
}
type Request struct {
	mergeComputedDistinct func([]computedDistinctBucket, int, int) ([]int64, error)
	ComputedCollection    *ComputedCollectionDefinition `json:"computedCollection,omitempty"`

	Pipeline         *ReadPipeline `json:"pipeline,omitempty"`
	Version          int           `json:"version,omitempty"`
	Nodes            []QueryNode   `json:"nodes,omitempty"`
	Result           *QueryResult  `json:"result,omitempty"`
	Limits           *QueryLimits  `json:"limits,omitempty"`
	Collections      []string      `json:"collections,omitempty"`
	After            string        `json:"after,omitempty"`
	Initial          *Operation    `json:"initial,omitempty"`
	Enabled          *bool         `json:"enabled,omitempty"`
	RetentionBytes   int64         `json:"retentionBytes,omitempty"`
	RetentionSeconds int           `json:"retentionSeconds,omitempty"`
	WaitMS           int           `json:"waitMs,omitempty"`
	WatchCaller      string        `json:"-"`
	TimeoutMS        int           `json:"timeoutMs,omitempty"`
	Diagnostics      bool          `json:"diagnostics,omitempty"`
	Database         string        `json:"database,omitempty"`
	Collection       string        `json:"collection,omitempty"`
	Name             string        `json:"name,omitempty"`
	Adapter          string        `json:"adapter,omitempty"`
	Engine           string        `json:"engine,omitempty"`
	Fields           []Field       `json:"fields,omitempty"`
	PrimaryKey       []string      `json:"primaryKey,omitempty"`
	Index            *Index        `json:"index,omitempty"`
	Key              Record        `json:"key,omitempty"`
	Records          []Record      `json:"records,omitempty"`
	Set              Record        `json:"set,omitempty"`
	Increment        Record        `json:"increment,omitempty"`
	ConflictIndex    string        `json:"conflictIndex,omitempty"`
	IfVersion        int64         `json:"ifVersion,omitempty"`
	MaxAffected      int           `json:"maxAffected,omitempty"`
	All              bool          `json:"all,omitempty"`
	Confirm          bool          `json:"confirm,omitempty"`
	App              string        `json:"app,omitempty"`
	Label            string        `json:"label,omitempty"`
	ID               string        `json:"id,omitempty"`
	Access           string        `json:"access,omitempty"`
	// Backup app provider arguments (see the database app's docs/backups.md).
	InstallWide   bool `json:"install_wide,omitempty"`
	Download      bool `json:"download,omitempty"`
	PrepareStream bool `json:"prepare_stream,omitempty"`
	// Refresh makes collection_stats measure again instead of answering from
	// its short cache.
	Refresh bool `json:"refresh,omitempty"`
	Query
	GroupBy    []string    `json:"groupBy,omitempty"`
	Metrics    []Metric    `json:"metrics,omitempty"`
	Lookups    []Lookup    `json:"lookups,omitempty"`
	Buckets    []Bucket    `json:"buckets,omitempty"`
	Operations []Operation `json:"operations,omitempty"`
	// Relational reads: related_read, joined_page and joined_aggregate.
	As        string        `json:"as,omitempty"`
	Joins     []RelJoin     `json:"joins,omitempty"`
	Computed  []RelComputed `json:"computed,omitempty"`
	Filter    *Filter       `json:"filter,omitempty"`
	Distinct  []string      `json:"distinct,omitempty"`
	Pick      *RelPick      `json:"pick,omitempty"`
	Group     *RelGroup     `json:"group,omitempty"`
	Relation  *RelRelation  `json:"relation,omitempty"`
	Match     *Filter       `json:"match,omitempty"`
	Derived   []RelDerived  `json:"derived,omitempty"`
	Branches  []RelBranch   `json:"branches,omitempty"`
	Rollup    *RelRollup    `json:"rollup,omitempty"`
	Offset    int           `json:"offset,omitempty"`
	Count     bool          `json:"count,omitempty"`
	analytics *analyticsPlan
}
type Operation struct {
	Op      string  `json:"op"`
	Request Request `json:"args"`
}
type Error struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

func (e *Error) Error() string                    { return e.Code + ": " + e.Message }
func fail(code, format string, args ...any) error { return &Error{code, fmt.Sprintf(format, args...)} }
func Invalid(format string, args ...any) error    { return fail("invalid_argument", format, args...) }

const MaxRecords = 1000
const MaxIndexBuildRecords = 10000

// MaxNativeIndexBuildRecords bounds AptevaDB's synchronous index builds,
// which run natively (0.5–0.9 s for 328k records of 600 bytes).
const MaxNativeIndexBuildRecords = 1000000
const MaxQueryWorkBytes = 16 << 20
const MaxBytes = 4 << 20

var ident = regexp.MustCompile(`^[a-z][a-z0-9_]{0,63}$`)

func nameOK(s string) error {
	if !ident.MatchString(s) {
		return Invalid("invalid name %q; use lowercase letters, digits and underscores", s)
	}
	return nil
}
func decode(b []byte, dst any) error {
	d := json.NewDecoder(bytes.NewReader(b))
	d.UseNumber()
	return d.Decode(dst)
}
func marshal(v any) []byte { b, _ := json.Marshal(v); return b }
func (c Collection) field(n string) (Field, error) {
	for _, f := range c.Fields {
		if f.Name == n {
			return f, nil
		}
	}
	if c.ComputedCollection != nil {
		return Field{}, Invalid("unknown field %q", n)
	}
	switch n {
	case "_created_at", "_updated_at":
		return Field{Name: n, Type: "datetime"}, nil
	case "_version":
		return Field{Name: n, Type: "integer"}, nil
	}
	return Field{}, Invalid("unknown field %q", n)
}
func (c Collection) isPK(n string) bool {
	for _, p := range c.PrimaryKey {
		if p == n {
			return true
		}
	}
	return false
}
func normalize(f Field, v any) (any, error) {
	if v == nil {
		if f.Nullable {
			return nil, nil
		}
		return nil, Invalid("%s cannot be null", f.Name)
	}
	switch f.Type {
	case "text":
		if s, ok := v.(string); ok && utf8.ValidString(s) {
			return s, nil
		}
	case "integer":
		s, ok := v.(string)
		if !ok {
			return nil, Invalid("%s must be a decimal string (int64)", f.Name)
		}
		n, e := strconv.ParseInt(s, 10, 64)
		if e == nil {
			return strconv.FormatInt(n, 10), nil
		}
	case "number":
		var n float64
		var err error
		switch x := v.(type) {
		case json.Number:
			n, err = x.Float64()
		case float64:
			n = x
		case int:
			n = float64(x)
		default:
			return nil, Invalid("%s must be a number", f.Name)
		}
		if err == nil && !math.IsNaN(n) && !math.IsInf(n, 0) {
			if n == 0 {
				n = 0
			}
			return n, nil
		}
	case "boolean":
		if b, ok := v.(bool); ok {
			return b, nil
		}
	case "datetime":
		if s, ok := v.(string); ok {
			t, e := time.Parse(time.RFC3339Nano, s)
			if e == nil && t.Year() >= 1 && t.Year() <= 9999 && t.Nanosecond()%1000 == 0 {
				return t.UTC().Format("2006-01-02T15:04:05.000000Z"), nil
			}
		}
	case "json":
		b, e := json.Marshal(v)
		if e == nil {
			var out any
			if decode(b, &out) == nil {
				return out, nil
			}
		}
	}
	return nil, Invalid("invalid %s value for %s", f.Type, f.Name)
}
func newCollection(r Request) (Collection, error) {
	c := Collection{Name: r.Collection, Fields: r.Fields, PrimaryKey: r.PrimaryKey, Indexes: []Index{}, Version: 1}
	if err := nameOK(c.Name); err != nil {
		return c, err
	}
	if len(c.Fields) > 128 {
		return c, Invalid("at most 128 fields")
	}
	seen := map[string]bool{}
	for _, f := range c.Fields {
		if err := nameOK(f.Name); err != nil {
			return c, err
		}
		if seen[f.Name] {
			return c, Invalid("duplicate field %s", f.Name)
		}
		seen[f.Name] = true
		switch f.Type {
		case "text", "integer", "number", "boolean", "datetime", "json":
		default:
			return c, Invalid("unknown field type %s", f.Type)
		}
	}
	if len(c.PrimaryKey) == 0 {
		c.PrimaryKey = []string{"id"}
		if !seen["id"] {
			c.Fields = append([]Field{{Name: "id", Type: "text"}}, c.Fields...)
		}
	}
	if len(c.PrimaryKey) > 8 {
		return c, Invalid("at most 8 primary key fields")
	}
	if len(c.Fields) > 128 {
		return c, Invalid("at most 128 fields including the default id")
	}
	seen = map[string]bool{}
	for _, p := range c.PrimaryKey {
		f, e := c.field(p)
		if e != nil {
			return c, e
		}
		if seen[p] || f.Nullable || f.Type == "json" || p[0] == '_' {
			return c, Invalid("primary key fields must be distinct, declared, non-null scalars")
		}
		seen[p] = true
	}
	return c, nil
}
func validateIndex(c Collection, idx *Index) error {
	if idx == nil {
		return Invalid("index is required")
	}
	if e := nameOK(idx.Name); e != nil {
		return e
	}
	if idx.Name == "primary" {
		return Invalid("primary is reserved")
	}
	if len(idx.Fields) == 0 || len(idx.Fields) > 8 {
		return Invalid("indexes require 1–8 fields")
	}
	seen := map[string]bool{}
	for i, o := range idx.Fields {
		f, e := c.field(o.Field)
		if e != nil {
			return e
		}
		if f.Type == "json" || seen[o.Field] {
			return Invalid("index fields must be distinct scalars")
		}
		seen[o.Field] = true
		if o.Direction == "" {
			idx.Fields[i].Direction = "asc"
		} else if o.Direction != "asc" && o.Direction != "desc" {
			return Invalid("direction must be asc or desc")
		}
	}
	return nil
}
func normalizeRecord(c Collection, r Record) (Record, error) {
	out := make(Record, len(c.Fields)+3)
	for k := range r {
		if _, e := c.field(k); e != nil {
			return nil, e
		}
		if k[0] == '_' {
			return nil, Invalid("metadata is read-only")
		}
	}
	// Avoid marshaling every scalar record just to enforce the 1 MiB limit.
	// JSON/map values still take the exact path; scalar records use a
	// conservative escaped-size estimate and only marshal when near the limit.
	sizeHint := 2
	exactSize := false
	for _, f := range c.Fields {
		v, e := normalize(f, r[f.Name])
		if e != nil {
			return nil, e
		}
		out[f.Name] = v
		sizeHint += len(f.Name) + 3 // quotes/colon plus comma slack
		switch x := v.(type) {
		case nil:
			sizeHint += 4
		case string:
			sizeHint += jsonStringSize(x)
		case bool:
			if x {
				sizeHint += 4
			} else {
				sizeHint += 5
			}
		case float64:
			sizeHint += len(strconv.FormatFloat(x, 'g', -1, 64))
		default:
			exactSize = true
		}
	}
	if exactSize || sizeHint > 1<<20 {
		if len(marshal(out)) > 1<<20 {
			return nil, fail("resource_limit", "record exceeds 1 MiB")
		}
	}
	return out, nil
}

func jsonStringSize(s string) int {
	n := 2 // surrounding quotes
	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '"', '\\':
			n += 2
		case '\b', '\f', '\n', '\r', '\t':
			n += 2
		case 0, 1, 2, 3, 4, 5, 6, 7, 11, 14, 15, 16, 17, 18, 19, 20, 21, 22, 23, 24, 25, 26, 27, 28, 29, 30, 31:
			n += 6 // \\u00XX
		default:
			n++
		}
	}
	return n
}

// primary returns the canonical key text stored by adapters. It must match
// primaryNormalized for every key, as Pebble compares the text byte for byte.
func primary(c Collection, r Record) (string, error) {
	vals := []any{}
	for _, p := range c.PrimaryKey {
		f, _ := c.field(p)
		v, e := normalize(f, r[p])
		if e != nil {
			return "", e
		}
		vals = append(vals, v)
	}
	if s, ok := vals[0].(string); len(vals) == 1 && ok && !c.computedGroup() && plainKey(s) {
		if len(s)+4 > 2048 {
			return "", Invalid("primary key exceeds 2048 bytes")
		}
		return `["` + s + `"]`, nil
	}
	b := marshal(vals)
	if len(b) > 2048 && !c.computedGroup() {
		return "", Invalid("primary key exceeds 2048 bytes")
	}
	return string(b), nil
}

func primaryNormalized(c Collection, r Record) (string, error) {
	if c.computedGroup() {
		return primary(c, r)
	}
	if len(c.PrimaryKey) == 1 {
		p := c.PrimaryKey[0]
		f, _ := c.field(p)
		if (f.Type == "text" || f.Type == "integer" || f.Type == "datetime") && r[p] != nil {
			s := r[p].(string)
			if plainKey(s) {
				if len(s)+4 > 2048 {
					return "", Invalid("primary key exceeds 2048 bytes")
				}
				return `["` + s + `"]`, nil
			}
		}
	}
	return primary(c, r)
}

// plainKey reports whether a single string key is stored verbatim between
// quotes. json.Marshal would also escape &, <, > and U+2028/2029 in it.
func plainKey(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] == '"' || s[i] == '\\' {
			return false
		}
	}
	return true
}

// alternateKey returns the other text a single string key may have on disk:
// before 0.5.0 every key went through json.Marshal, and until 0.24.0 index
// builds still wrote that form as the record reference.
func alternateKey(pk string) (string, bool) {
	if !strings.ContainsAny(pk, "&<>\u2028\u2029\\") {
		return "", false
	}
	var values []string
	if json.Unmarshal([]byte(pk), &values) != nil || len(values) != 1 || !plainKey(values[0]) {
		return "", false
	}
	raw, escaped := `["`+values[0]+`"]`, string(marshal(values))
	if raw == escaped {
		return "", false
	}
	if pk == raw {
		return escaped, true
	}
	return raw, true
}
func keyOf(c Collection, r Record) Record {
	k := Record{}
	for _, p := range c.PrimaryKey {
		k[p] = r[p]
	}
	return k
}
