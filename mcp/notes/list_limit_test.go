package main

import (
	"fmt"
	"testing"
)

func TestListNotesLimit(t *testing.T) {
	db := testDB(t)
	const p = "proj"

	for i := 0; i < 520; i++ {
		if _, err := createNoteFromArgs(db, p, map[string]any{"title": fmt.Sprintf("note %d", i)}); err != nil {
			t.Fatal(err)
		}
	}

	cases := []struct {
		name  string
		limit int
		want  int
	}{
		{"above max is capped at 500", 1000, 500},
		{"zero means default 100", 0, 100},
		{"negative means default 100", -5, 100},
		{"explicit small limit honored", 7, 7},
	}
	for _, c := range cases {
		got, err := listNotes(db, p, noteFilter{Limit: c.limit})
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		if len(got) != c.want {
			t.Fatalf("%s: limit %d returned %d notes, want %d", c.name, c.limit, len(got), c.want)
		}
	}
}
