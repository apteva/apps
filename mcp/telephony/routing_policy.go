package main

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"regexp"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// A policy can only choose a label. Its caller owns the set of available
// labels and the operation behind each one. No user expression is executable.
type routingPolicy struct {
	location      *time.Location
	Rules         []policyRule   `json:"rules,omitempty"`
	Otherwise     string         `json:"otherwise,omitempty"`
	FunctionID    int64          `json:"function_id,omitempty"`
	FunctionStage string         `json:"function_stage,omitempty"`
	TimeoutMS     int            `json:"timeout_ms,omitempty"`
	Timezone      string         `json:"timezone,omitempty"`
	Variables     map[string]any `json:"variables,omitempty"`
}

type policyRule struct {
	When    policyCondition `json:"when"`
	Outcome string          `json:"outcome"`
}

type policyCondition struct {
	All     []policyCondition `json:"all,omitempty"`
	Any     []policyCondition `json:"any,omitempty"`
	Not     *policyCondition  `json:"not,omitempty"`
	Field   string            `json:"field,omitempty"`
	Op      string            `json:"op,omitempty"`
	Value   any               `json:"value,omitempty"`
	pattern *regexp.Regexp
}

type policyResult struct {
	Event      string `json:"event"`
	Outcome    string `json:"outcome"`
	Source     string `json:"source"`
	Reason     string `json:"reason,omitempty"`
	Rule       int    `json:"rule,omitempty"`
	DurationMS int64  `json:"duration_ms"`
}

type policyOptions map[string]string

var policyKey = regexp.MustCompile(`^[a-zA-Z][a-zA-Z0-9_-]{0,47}$`)
var policyField = regexp.MustCompile(`^(caller|called|event|attempt|node_attempt|node_id|call_id|hour|minute|weekday|local_time|date|offer_count|last_offer\.(outcome|destination_id)|last_decision\.(status|outcome)|queue\.(status|reason|position|waiting_callers|waiting_seconds|priority|offers|queue_id|wake_reason|freed_destination_id)|target\.(kind|id|source)|(?:digits|number|variables)\.[a-zA-Z0-9_.:-]{1,128})$`)

func strictPolicyJSON(raw []byte, out any) error {
	dec := json.NewDecoder(strings.NewReader(string(raw)))
	dec.DisallowUnknownFields()
	if err := dec.Decode(out); err != nil {
		return err
	}
	if dec.Decode(new(any)) != io.EOF {
		return errors.New("expected one JSON value")
	}
	return nil
}

func parsePolicy(value any, options policyOptions) (*routingPolicy, error) {
	raw, err := json.Marshal(value)
	if err != nil || len(raw) > 16384 {
		return nil, errors.New("policy must fit in 16 KiB")
	}
	p := &routingPolicy{TimeoutMS: 2000, Timezone: "UTC"}
	if err = strictPolicyJSON(raw, p); err != nil {
		return nil, err
	}
	if p.TimeoutMS < 100 || p.TimeoutMS > 5000 {
		return nil, errors.New("policy timeout_ms must be 100–5000")
	}
	if p.Timezone == "" || p.Timezone == "Local" {
		return nil, errors.New("specify an IANA timezone")
	}
	if p.location, err = time.LoadLocation(p.Timezone); err != nil {
		return nil, errors.New("unknown policy timezone")
	}
	var supplied map[string]json.RawMessage
	if err := json.Unmarshal(raw, &supplied); err != nil {
		return nil, err
	}
	if supplied["function_id"] != nil && p.FunctionID <= 0 || p.FunctionStage != "" && (p.FunctionID == 0 || !functionStagePattern.MatchString(p.FunctionStage)) {
		return nil, errors.New("invalid policy function or stage")
	}
	if len(p.Rules) > 32 || len(p.Rules) == 0 && p.FunctionID == 0 {
		return nil, errors.New("configure 1–32 rules or a positive function_id")
	}
	if p.FunctionID != 0 && p.Otherwise != "" {
		return nil, errors.New("choose either otherwise or a function for unmatched rules")
	}
	if p.Otherwise != "" && options[p.Otherwise] == "" {
		return nil, fmt.Errorf("unknown otherwise outcome %q", p.Otherwise)
	}
	budget := 128
	for i := range p.Rules {
		r := &p.Rules[i]
		if options[r.Outcome] == "" {
			return nil, fmt.Errorf("rule %d has an unknown outcome %q", i+1, r.Outcome)
		}
		if err = r.When.validate(0, &budget); err != nil {
			return nil, fmt.Errorf("rule %d: %w", i+1, err)
		}
	}
	return p, nil
}

func branchPolicy(n routingNode) (*routingPolicy, error) {
	if n.Next != "" || n.Branches["fallback"] == "" || len(n.Branches) < 2 || len(n.Branches) > 33 {
		return nil, errors.New("use 1–32 named branches and a fallback, without next")
	}
	for label, id := range n.Branches {
		if !policyKey.MatchString(label) || !routingIDPattern.MatchString(id) {
			return nil, fmt.Errorf("invalid branch label or missing step for %q", label)
		}
	}
	return parsePolicy(n.Config, n.Branches)
}

func policyScalar(v any) bool {
	switch v.(type) {
	case string, float64, bool:
		return true
	}
	return false
}

func (c *policyCondition) validate(depth int, budget *int) error {
	(*budget)--
	if depth > 6 || *budget < 0 {
		return errors.New("maximum 6 nested levels and 128 conditions per policy")
	}
	count := 0
	if c.Not != nil {
		count++
	}
	if c.All != nil {
		count++
	}
	if c.Any != nil {
		count++
	}
	if count > 0 {
		if count != 1 || c.Field != "" || c.Op != "" || c.Value != nil {
			return errors.New("use one of all, any or not per group")
		}
		if c.Not != nil {
			return c.Not.validate(depth+1, budget)
		}
		children := c.All
		if c.Any != nil {
			children = c.Any
		}
		if len(children) == 0 {
			return errors.New("empty condition group")
		}
		for i := range children {
			if err := children[i].validate(depth+1, budget); err != nil {
				return err
			}
		}
		return nil
	}
	if !policyField.MatchString(c.Field) {
		return fmt.Errorf("unknown field %q", c.Field)
	}
	switch c.Op {
	case "exists", "missing":
		if c.Value == nil {
			return nil
		}
	case "eq", "ne":
		if policyScalar(c.Value) {
			return nil
		}
	case "in", "not_in":
		values, ok := c.Value.([]any)
		if ok && len(values) > 0 && len(values) <= 100 {
			for _, v := range values {
				if !policyScalar(v) {
					return errors.New("list values must be strings, numbers or booleans")
				}
			}
			return nil
		}
	case "lt", "lte", "gt", "gte":
		if _, ok := c.Value.(float64); ok {
			return nil
		}
	case "prefix", "suffix", "contains", "matches":
		if s, ok := c.Value.(string); ok && s != "" && len(s) <= 512 {
			if c.Op == "matches" {
				re, err := regexp.Compile(s)
				if err != nil {
					return err
				}
				c.pattern = re
			}
			return nil
		}
	case "between":
		// Inclusive numeric interval, or a half-open local time range (including overnight).
		if pair, ok := c.Value.([]any); ok && len(pair) == 2 {
			if c.Field == "local_time" {
				for _, v := range pair {
					s, ok := v.(string)
					if _, err := time.Parse("15:04", s); !ok || err != nil || len(s) != 5 {
						return errors.New("expected two times in HH:MM")
					}
				}
				if pair[0] != pair[1] {
					return nil
				}
			} else if low, ok := pair[0].(float64); ok {
				if high, ok := pair[1].(float64); ok && low <= high {
					return nil
				}
			}
		}
	default:
		return fmt.Errorf("unsupported comparison %q", c.Op)
	}
	return fmt.Errorf("invalid value for %s on %s", c.Op, c.Field)
}

func (c policyCondition) matches(fields map[string]any) bool {
	if c.Not != nil {
		return !c.Not.matches(fields)
	}
	if c.All != nil {
		for _, part := range c.All {
			if !part.matches(fields) {
				return false
			}
		}
		return true
	}
	if c.Any != nil {
		for _, part := range c.Any {
			if part.matches(fields) {
				return true
			}
		}
		return false
	}
	value, ok := routingTemplateValue(fields, c.Field)
	if !ok || value == nil {
		return c.Op == "missing"
	}
	if c.Op == "exists" {
		return true
	}
	if !policyScalar(value) {
		return false
	}
	switch c.Op {
	case "eq":
		return value == c.Value
	case "ne":
		return value != c.Value
	case "in", "not_in":
		for _, item := range c.Value.([]any) {
			if item == value {
				return c.Op == "in"
			}
		}
		return c.Op == "not_in"
	case "between":
		pair := c.Value.([]any)
		if c.Field == "local_time" {
			now := value.(string)
			start, end := pair[0].(string), pair[1].(string)
			if start > end {
				return now >= start || now < end
			}
			return now >= start && now < end
		}
		n, ok := value.(float64)
		return ok && n >= pair[0].(float64) && n <= pair[1].(float64)
	case "lt", "lte", "gt", "gte":
		n, ok := value.(float64)
		if !ok {
			return false
		}
		v := c.Value.(float64)
		switch c.Op {
		case "lt":
			return n < v
		case "lte":
			return n <= v
		case "gt":
			return n > v
		default:
			return n >= v
		}
	case "prefix", "suffix", "contains", "matches":
		s, ok := value.(string)
		if !ok {
			return false
		}
		v := c.Value.(string)
		switch c.Op {
		case "prefix":
			return strings.HasPrefix(s, v)
		case "suffix":
			return strings.HasSuffix(s, v)
		case "contains":
			return strings.Contains(s, v)
		default:
			return c.pattern.MatchString(s)
		}
	}
	return false
}

func (p *routingPolicy) fields(raw json.RawMessage, event string, at time.Time) map[string]any {
	var m map[string]any
	if json.Unmarshal(raw, &m) != nil || m == nil {
		m = map[string]any{}
	}
	t := at.In(p.location)
	m["event"], m["timezone"], m["local_time"], m["date"] = event, p.Timezone, t.Format("15:04"), t.Format("2006-01-02")
	m["weekday"], m["hour"], m["minute"] = strings.ToLower(t.Format("Mon")), float64(t.Hour()), float64(t.Minute())
	m["variables"] = p.Variables
	offers, _ := m["previous_offers"].([]any)
	m["offer_count"] = float64(len(offers))
	if len(offers) > 0 {
		m["last_offer"] = offers[len(offers)-1]
	}
	if ds, _ := m["previous_decisions"].([]any); len(ds) > 0 {
		last, _ := ds[len(ds)-1].(map[string]any)
		res, _ := last["result"].(map[string]any)
		outcome := res["outcome"]
		if policies, ok := res["policies"].([]any); outcome == nil && ok && len(policies) > 0 && last["status"] != "timed_out" && last["status"] != "canceled" {
			lastPolicy, _ := policies[len(policies)-1].(map[string]any)
			outcome = lastPolicy["outcome"]
		}
		m["last_decision"] = map[string]any{"status": last["status"], "outcome": outcome}
	}
	return m
}

func (p *routingPolicy) evaluate(work context.Context, ctx *sdk.AppCtx, event string, fields map[string]any, options policyOptions, fallback, mock string) (result policyResult) {
	start := time.Now()
	result = policyResult{Event: event, Outcome: fallback, Source: "fallback"}
	defer func() { result.DurationMS = time.Since(start).Milliseconds() }()
	for i, r := range p.Rules {
		if r.When.matches(fields) {
			result.Source, result.Rule, result.Outcome = "rule", i+1, r.Outcome
			return
		}
	}
	if p.FunctionID == 0 {
		if p.Otherwise != "" {
			result.Source, result.Outcome = "otherwise", p.Otherwise
		} else {
			result.Reason = "no_match"
		}
		return
	}
	if ctx == nil { // simulation never calls a live function
		if options[mock] != "" {
			result.Outcome, result.Source = mock, "mock"
		} else {
			result.Reason = "missing_or_unknown_mock"
		}
		return
	}
	callCtx, cancel := context.WithTimeout(work, time.Duration(p.TimeoutMS)*time.Millisecond)
	defer cancel()
	deadline, _ := callCtx.Deadline()
	fields["deadline_at"] = ringTime(deadline)
	raw, e := json.Marshal(fields)
	if e != nil || len(raw) > 128*1024 {
		result.Reason = "invalid_context"
		return
	}
	var out struct {
		Status   string `json:"status"`
		Response string `json:"response"`
	}
	err := sdk.CallAppResultContext(callCtx, ctx.PlatformAPI(), "functions", "functions_invoke", functionInvokeInput(p.FunctionID, p.FunctionStage, raw), &out)
	if callCtx.Err() != nil || !time.Now().Before(deadline) {
		result.Reason = "timed_out"
		return
	}
	if err != nil || out.Status != "ok" {
		result.Reason = "function_failed"
		return
	}
	label, why, ok := policyResponse(out.Response, fields["decision_id"], options)
	if !ok {
		result.Reason = "invalid_response"
		return
	}
	result.Source, result.Outcome, result.Reason = "function", label, why
	return
}

func policyResponse(raw string, id any, options policyOptions) (string, string, bool) {
	if len(raw) > 4096 {
		return "", "", false
	}
	var v any
	if json.Unmarshal([]byte(raw), &v) != nil {
		return "", "", false
	}
	var label, reason string
	switch x := v.(type) {
	case bool:
		if options["yes"] != "" && options["no"] != "" {
			label = "no"
			if x {
				label = "yes"
			}
		} else {
			label = "deny"
			if x {
				label = "allow"
			}
		}
	case string:
		label = x
	case map[string]any:
		var reply struct {
			Outcome    string `json:"outcome"`
			Reason     string `json:"reason"`
			DecisionID string `json:"decision_id"`
		}
		if strictPolicyJSON([]byte(raw), &reply) != nil || reply.DecisionID != "" && reply.DecisionID != id {
			return "", "", false
		}
		label, reason = reply.Outcome, reply.Reason
	}
	return label, reason, options[label] != "" && len(reason) <= 256 && !strings.ContainsAny(reason, "\r\n\x00")
}
