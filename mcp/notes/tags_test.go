package main

import "testing"

func TestNormalizeTagsCaseInsensitiveDedup(t *testing.T) {
	cases := []struct {
		name string
		in   any
		want string
	}{
		{"array keeps first spelling", []any{"Ideas", "ideas", "IDEAS"}, `["Ideas"]`},
		{"array preserves order of the rest", []any{"Work", "ideas", "work", "Todo", "IDEAS", "todo"}, `["Work","ideas","Todo"]`},
		{"string slice", []string{"Ideas", "ideas", " IDEAS ", "draft"}, `["Ideas","draft"]`},
		{"comma-separated string keeps first spelling", "Ideas, ideas,IDEAS", `["Ideas"]`},
		{"comma-separated string preserves order", "work, Ideas, WORK, todo, ideas, , Todo", `["work","Ideas","todo"]`},
		{"nil", nil, `[]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			got, err := normalizeTags(tc.in)
			if err != nil {
				t.Fatalf("normalizeTags(%v) error: %v", tc.in, err)
			}
			if got != tc.want {
				t.Fatalf("normalizeTags(%v) = %s, want %s", tc.in, got, tc.want)
			}
		})
	}
}
