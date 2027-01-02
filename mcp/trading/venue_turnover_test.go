package main

import "testing"

func TestCompletedTurnover(t *testing.T) {
	const end = int64(1798898400)
	row := func(s int64, n string) any { return []any{float64(s), 0., 0., 0., 0., 999., n} }
	rows := []any{row(end, "20000"), row(end-3900, "1500"), row(end-3600, "22.5"), row((end-300)*1000, "45"), row(end-300, "45"), row(end-600, "NaN")}
	if n := completedTurnover(rows, end); n != 67.5 {
		t.Fatal(n)
	}
}
