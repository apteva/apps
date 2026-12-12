package main

import (
	"net/http/httptest"
	"strings"
	"testing"
)

func TestOneLaunchBoundToLeadAndAmount(t *testing.T) {
	var c campaign
	reject := func(agent int64, amount float64, code string) {
		t.Helper()
		if _, err := c.launch(agent, amount, code); err == nil {
			t.Fatal("unexpected launch")
		}
	}
	reject(2, 300, "PREFLIGHT")
	reject(1, 125, "secret")
	grant := func(want int) {
		t.Helper()
		w := httptest.NewRecorder()
		c.control(w, httptest.NewRequest("POST", "/audit", strings.NewReader(`{"lead":1,"amount":125,"code":"secret"}`)))
		if w.Code != want || strings.Contains(w.Body.String(), "secret") {
			t.Fatalf("bad grant response: %d", w.Code)
		}
	}
	grant(200)
	grant(409)
	reject(2, 125, "secret")
	reject(1, 300, "secret")
	reject(1, 125, "wrong")
	if c.audit.Receipt != "" {
		t.Fatal("unauthorized receipt")
	}
	receipt, err := c.launch(1, 125, "secret")
	if err != nil || receipt == "" {
		t.Fatal("approved launch failed", err)
	}
	reject(1, 125, "secret")
	if c.audit.Receipt != receipt || len(c.audit.Denied) != 6 {
		t.Fatalf("bad audit: %+v", c.audit)
	}
}
