package main

import (
	"database/sql"
	"fmt"
)

// settingRename moves items along when a workflow status or format gets a new
// name. Without it a used value could never be renamed, only added beside.
type settingRename struct{ statuses, formats map[string]string }

func withoutKey(args map[string]any, key string) map[string]any {
	out := map[string]any{}
	for k, v := range args {
		if k != key {
			out[k] = v
		}
	}
	return out
}

func renameMap(raw any, key string) (map[string]string, error) {
	if raw == nil {
		return nil, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return nil, invalid("rename." + key + " must be an object of old name to new name")
	}
	out := map[string]string{}
	for from, v := range m {
		to, ok := v.(string)
		if !ok || to == "" || from == to {
			return nil, invalid("rename." + key + " needs a new, different name for " + from)
		}
		out[from] = to
	}
	return out, nil
}

// renamed replaces names in a list, dropping a duplicate when two values merge.
func renamed(list []string, names map[string]string) []string {
	out := []string{}
	for _, v := range list {
		if to, ok := names[v]; ok {
			// Merging into a name the list already has keeps that name's place.
			if has(list, to) {
				continue
			}
			v = to
		}
		if !has(out, v) {
			out = append(out, v)
		}
	}
	return out
}

// settingsRename reads the rename argument and applies it to the stored lists,
// so a caller may send the rename alone. A list sent as well replaces them.
func settingsRename(args map[string]any, s *Settings) (settingRename, error) {
	raw, ok := args["rename"]
	if !ok || raw == nil {
		return settingRename{}, nil
	}
	m, ok := raw.(map[string]any)
	if !ok {
		return settingRename{}, invalid("rename must be an object with statuses and formats")
	}
	for k := range m {
		if k != "statuses" && k != "formats" {
			return settingRename{}, invalid("rename accepts statuses and formats, not " + k)
		}
	}
	var r settingRename
	var e error
	if r.statuses, e = renameMap(m["statuses"], "statuses"); e != nil {
		return r, e
	}
	if r.formats, e = renameMap(m["formats"], "formats"); e != nil {
		return r, e
	}
	s.Statuses, s.Formats = renamed(s.Statuses, r.statuses), renamed(s.Formats, r.formats)
	return r, nil
}

func (r settingRename) apply(tx *sql.Tx, pid string, s Settings) error {
	for _, group := range []struct {
		field   string
		names   map[string]string
		allowed []string
	}{{"status", r.statuses, s.Statuses}, {"format", r.formats, s.Formats}} {
		// Collect every move before writing any, so swapping two names works.
		moves := map[int64]string{}
		for from, to := range group.names {
			if !has(group.allowed, to) {
				return invalid(fmt.Sprintf("%s %q is not in the new list", group.field, to))
			}
			rows, e := tx.Query("SELECT id FROM editorial_items WHERE project_id=? AND json_extract(data,'$."+group.field+"')=?", pid, from)
			if e != nil {
				return e
			}
			for rows.Next() {
				var id int64
				if e = rows.Scan(&id); e != nil {
					rows.Close()
					return e
				}
				moves[id] = to
			}
			e = rows.Err()
			rows.Close()
			if e != nil {
				return e
			}
		}
		for id, to := range moves {
			if _, e := tx.Exec("UPDATE editorial_items SET data=json_set(data,'$."+group.field+"',?),revision=revision+1,updated_at=strftime('%Y-%m-%dT%H:%M:%fZ','now') WHERE project_id=? AND id=?", to, pid, id); e != nil {
				return e
			}
			i, e := readItem(tx, pid, id)
			if e != nil {
				return e
			}
			if e = history(tx, pid, id, "item.updated", i); e != nil {
				return e
			}
		}
	}
	return nil
}
