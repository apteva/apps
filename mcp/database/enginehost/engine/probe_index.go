package engine

import "sort"

const (
	probeSampleRows = 65 // enough to tell a selective key from a broad one
	probeSamples    = 64 // sample at probes 1, 2, 4 ... up to this one
)

// probeIndex picks the index a join or exists probe seeks through. Results never
// depend on it. A unique index the probe fully binds wins. Otherwise an index
// whose bound fields include another's is better; between unrelated ones, such as
// centre and phone, the first few probes count which returns fewer records.
type probeIndex struct {
	options []probeOption
	probes  int
}
type probeOption struct {
	name   string
	bound  map[string]bool // fields an equality seek uses
	on     int             // how many of them are related fields
	sample int
}

// newProbeIndex returns nil when no index starts with a related field.
func newProbeIndex(c Collection, related []string, where *Filter) *probeIndex {
	on, equal := map[string]bool{}, map[string]bool{}
	for _, name := range related {
		on[name], equal[name] = true, true
	}
	for _, term := range conjuncts(where) {
		if term.Op == "eq" && term.Value != nil {
			equal[term.Field] = true
		}
	}
	all := []probeOption{}
	leading := false
	for _, idx := range indexes(c) {
		o := probeOption{name: idx.Name, bound: map[string]bool{}}
		for _, f := range idx.Fields {
			if !equal[f.Field] {
				break
			}
			o.bound[f.Field] = true
			if on[f.Field] {
				o.on++
			}
		}
		if o.on == 0 {
			continue
		}
		leading = leading || on[idx.Fields[0].Field]
		if idx.Unique && len(o.bound) == len(idx.Fields) && on[idx.Fields[0].Field] {
			return &probeIndex{options: []probeOption{o}}
		}
		all = append(all, o)
	}
	if !leading {
		return nil
	}
	p := &probeIndex{}
	for i, a := range all {
		redundant := false
		for j, b := range all {
			if i != j && includes(b.bound, a.bound) && (len(b.bound) > len(a.bound) || j < i) {
				redundant = true
				break
			}
		}
		if !redundant {
			p.options = append(p.options, a)
		}
	}
	sort.SliceStable(p.options, func(i, j int) bool {
		a, b := p.options[i], p.options[j]
		return a.on > b.on || a.on == b.on && len(a.bound) > len(b.bound)
	})
	return p
}

func includes(all, some map[string]bool) bool {
	for name := range some {
		if !all[name] {
			return false
		}
	}
	return true
}

// hint names the index for one probe with these terms.
func (p *probeIndex) hint(tx transaction, c Collection, terms []Filter) (string, error) {
	if p == nil {
		return "", nil
	}
	if len(p.options) > 1 && p.probes < probeSamples && usesHints(tx) {
		p.probes++
		if p.probes&(p.probes-1) == 0 {
			if e := p.measure(tx, c, terms); e != nil {
				return "", e
			}
		}
	}
	best := &p.options[0]
	for i := range p.options {
		if p.options[i].sample < best.sample {
			best = &p.options[i]
		}
	}
	return best.name, nil
}

func (p *probeIndex) measure(tx transaction, c Collection, terms []Filter) error {
	for i := range p.options {
		o := &p.options[i]
		seek := []Filter{}
		for _, t := range conjuncts(&Filter{And: terms}) {
			if t.Op == "eq" && t.Value != nil && o.bound[t.Field] {
				seek = append(seek, t)
			}
		}
		rows, e := tx.find(c, Query{Where: conjunction(seek), Select: c.PrimaryKey, hint: o.name}, probeSampleRows)
		if e != nil {
			return e
		}
		o.sample += len(rows)
	}
	return nil
}

// usesHints is false for SQLite, whose own planner picks the index.
func usesHints(tx transaction) bool {
	switch t := tx.(type) {
	case cachedSchemaTx:
		return usesHints(t.transaction)
	case pipelineSchemaTx:
		return usesHints(t.transaction)
	case *sqliteTx:
		return false
	}
	return true
}
