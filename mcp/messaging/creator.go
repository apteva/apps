package main

// creator.go — who created a sender or identity (migration 024).
//
// Tool calls read the platform-owned Caller (agent, sibling app or
// delegated user). Dashboard HTTP calls read the operator header the
// server sets after authenticating the user. Model arguments are never
// consulted: a caller can't claim to be someone else.

import (
	"context"
	"net/http"
	"strconv"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

type creator struct {
	Type string // agent | app | user | system
	ID   string
	Name string
}

func creatorFromCaller(c *sdk.Caller) creator {
	if c == nil {
		return creator{}
	}
	switch {
	case c.AppName != "" || c.AppInstallID != 0:
		return creator{Type: "app", ID: strconv.FormatInt(c.AppInstallID, 10), Name: c.AppName}
	case c.AgentID != 0:
		name := c.ThreadRole
		if c.ThreadID != "" {
			name = strings.TrimSpace(name + " " + c.ThreadID)
		}
		return creator{Type: "agent", ID: strconv.FormatInt(c.AgentID, 10), Name: name}
	case c.SubjectID != "":
		return creator{Type: "user", ID: c.SubjectID, Name: c.SubjectEmail}
	}
	return creator{}
}

func creatorFromContext(ctx context.Context) creator {
	return creatorFromCaller(sdk.CallerFrom(ctx))
}

func creatorFromRequest(r *http.Request) creator {
	if name := strings.TrimSpace(r.Header.Get(sdk.HeaderBoundCallerAppName)); name != "" {
		return creator{Type: "app", ID: strings.TrimSpace(r.Header.Get("X-Apteva-Bound-Caller-Install-ID")), Name: name}
	}
	if id := strings.TrimSpace(r.Header.Get("X-Apteva-Operator-ID")); id != "" {
		return creator{Type: "user", ID: id}
	}
	if id := strings.TrimSpace(r.Header.Get("X-Apteva-Subject-ID")); id != "" {
		return creator{Type: "user", ID: id, Name: strings.TrimSpace(r.Header.Get("X-Apteva-Subject-Email"))}
	}
	return creator{}
}

// creatorFields renders the creator for API responses; nil when unknown.
func creatorFields(typ, id, name string) map[string]any {
	if typ == "" {
		return nil
	}
	return map[string]any{"type": typ, "id": id, "name": name}
}
