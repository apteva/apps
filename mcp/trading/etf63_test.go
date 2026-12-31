package main

import "testing"

func TestETFRanking(t *testing.T) {
	panel := map[string][]float64{}
	for _, pair := range etfPairs {
		p := make([]float64, 200)
		for i := range p {
			p[i] = 100 + float64(i)/10
		}
		panel[pair[0]] = p
	}
	r, e := etfScore(panel)
	if e != nil || r.Target != "SPXL" || r.Eligible != 13 {
		t.Fatal(r, e)
	}
	panel["SPY"][199] = 90
	if r, e := etfScore(panel); e != nil || r.Target != "QQQ" || r.Geared {
		t.Fatal(r, e)
	}
	for _, p := range panel {
		p[199] = 90
	}
	if r, e := etfScore(panel); e != nil || r.Target != "" || r.Eligible != 0 {
		t.Fatal(r, e)
	}
	panel["QQQ"][22] = 0
	if _, e := etfScore(panel); e == nil {
		t.Fatal("bad data accepted")
	}
	p := VenueExecutionProfile{}
	for _, pair := range etfPairs {
		for i, s := range pair {
			etfPaperCosts(&p, s)
			if p.SlippageBps+p.TakerFeeBps != float64((i+1)*10) {
				t.Fatal(s)
			}
		}
	}
}
