package main

import (
	"errors"
	"time"
)

// Queue statistics over entries that joined in [from, to). Waits are measured
// from joining to the adviser's answer (connected) or to leaving.
type queueStats struct {
	QueueID           string  `json:"queue_id"`
	Name              string  `json:"name"`
	Entered           int     `json:"entered"`
	Connected         int     `json:"connected"`
	Forwarded         int     `json:"forwarded"` // of connected: answered by an outside number
	Abandoned         int     `json:"abandoned"`
	TimedOut          int     `json:"timed_out"`
	Callback          int     `json:"callback"`
	Full              int     `json:"full"`
	Left              int     `json:"left"`
	WaitingNow        int     `json:"waiting_now"`
	AnsweredWithin30s int     `json:"answered_within_30s"`
	AvgWaitAnswered   float64 `json:"avg_wait_answered_seconds"`
	MaxWaitAnswered   int     `json:"max_wait_answered_seconds"`
	AvgWaitAbandoned  float64 `json:"avg_wait_abandoned_seconds"`
	ServiceLevel30s   float64 `json:"service_level_30s"`
	AnswerRate        float64 `json:"answer_rate"`
	sumAnswered       float64
	sumAbandoned      float64
}

func (a *App) queueStatistics(project, queueID, fromRaw, toRaw string) (map[string]any, error) {
	to := time.Now().UTC()
	from := to.Add(-24 * time.Hour)
	if fromRaw != "" {
		parsed, err := time.Parse(time.RFC3339, fromRaw)
		if err != nil {
			return nil, errors.New("from must be an RFC 3339 time")
		}
		from = parsed.UTC()
	}
	if toRaw != "" {
		parsed, err := time.Parse(time.RFC3339, toRaw)
		if err != nil {
			return nil, errors.New("to must be an RFC 3339 time")
		}
		to = parsed.UTC()
	}
	if !from.Before(to) || to.Sub(from) > 93*24*time.Hour {
		return nil, errors.New("the range must be positive and at most 93 days")
	}
	queues, err := a.listCallQueues(project)
	if err != nil {
		return nil, err
	}
	byID := map[string]*queueStats{}
	order := []*queueStats{}
	for _, q := range queues {
		if queueID != "" && q.ID != queueID {
			continue
		}
		s := &queueStats{QueueID: q.ID, Name: q.Name}
		byID[q.ID] = s
		order = append(order, s)
	}
	if queueID != "" && len(order) == 0 {
		return nil, errors.New("unknown queue")
	}
	outside := map[string]bool{}
	destinations, err := a.listRoutingDestinations(project)
	if err != nil {
		return nil, err
	}
	for _, d := range destinations {
		if d.Kind == "pstn" || d.Kind == "sip" {
			outside[d.ID] = true
		}
	}
	rows, err := a.db().db.Query(`SELECT queue_id,status,entered_at,connected_at,ended_at,destination_id FROM call_queue_entries WHERE project_id=? AND entered_at>=? AND entered_at<?`, project, ringTime(from), ringTime(to))
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	now := time.Now()
	for rows.Next() {
		var q, status, entered, connected, ended, destination string
		if err := rows.Scan(&q, &status, &entered, &connected, &ended, &destination); err != nil {
			return nil, err
		}
		s := byID[q]
		if s == nil {
			continue
		}
		start, _ := time.Parse(time.RFC3339Nano, entered)
		wait := func(end string) float64 {
			at, err := time.Parse(time.RFC3339Nano, end)
			if err != nil {
				at = now
			}
			return max(0, at.Sub(start).Seconds())
		}
		s.Entered++
		switch status {
		case "connected":
			w := wait(connected)
			s.Connected++
			if outside[destination] {
				s.Forwarded++
			}
			s.sumAnswered += w
			s.MaxWaitAnswered = max(s.MaxWaitAnswered, int(w))
			if w <= 30 {
				s.AnsweredWithin30s++
			}
		case "abandoned":
			s.Abandoned++
			s.sumAbandoned += wait(ended)
		case "timed_out":
			s.TimedOut++
		case "callback":
			s.Callback++
		case "full":
			s.Full++
		case "waiting", "offering":
			s.WaitingNow++
		default:
			s.Left++
		}
	}
	if err := rows.Err(); err != nil {
		return nil, err
	}
	for _, s := range order {
		if s.Connected > 0 {
			s.AvgWaitAnswered = round1(s.sumAnswered / float64(s.Connected))
		}
		if s.Abandoned > 0 {
			s.AvgWaitAbandoned = round1(s.sumAbandoned / float64(s.Abandoned))
		}
		if finished := s.Entered - s.WaitingNow; finished > 0 {
			s.AnswerRate = round1(100 * float64(s.Connected) / float64(finished))
			s.ServiceLevel30s = round1(100 * float64(s.AnsweredWithin30s) / float64(finished))
		}
	}
	return map[string]any{"from": ringTime(from), "to": ringTime(to), "queues": order}, nil
}

func round1(v float64) float64 { return float64(int(v*10+0.5)) / 10 }
