package main

import (
	"database/sql"
	"encoding/json"
	"fmt"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// Only allow public fields onto AppBus. Even the user-provided title can
// include private instructions, so identify missions by their numeric ID.
type missionEvent struct {
	Health    string       `json:"health,omitempty"`
	Trace     string       `json:"trace_id,omitempty"`
	MissionID int64        `json:"mission_id"`
	Lead      int64        `json:"lead_agent_id,omitempty"`
	From      string       `json:"from_state,omitempty"`
	To        string       `json:"to_state,omitempty"`
	Percent   *int         `json:"percent,omitempty"`
	Title     string       `json:"public_title,omitempty"`
	Featured  *missionCard `json:"featured,omitempty"`
	Revision  int64        `json:"revision,omitempty"`
}

type missionCard struct {
	Clear   bool   `json:"clear"`
	Title   string `json:"title"`
	Percent int    `json:"percent"`
}

func queueEvent(tx *sql.Tx, topic string, e missionEvent) error {
	var project, missionMode string
	id := e.MissionID
	if err := tx.QueryRow("SELECT project_id,mode FROM missions WHERE id=?", id).Scan(&project, &missionMode); err != nil {
		return err
	}
	if topic == "mission.state_changed" {
		percent, err := weightedPercent(tx, id)
		if err != nil {
			return err
		}
		e.Percent = &percent
	}
	if e.Percent != nil {
		e.Title = fmt.Sprintf("Mission #%d", id)
	}
	if topic == "mission.state_changed" {
		e.Featured = &missionCard{Title: e.Title, Percent: *e.Percent}
		if missionMode == continuous {
			e.Percent = nil
		}
		featured := id
		// A terminal transition still describes the closing mission. The shared
		// card returns to the most recently active remaining mission, if any.
		if e.To == statusDone || e.To == statusFailed || e.To == statusCancelled {
			var other int64
			err := tx.QueryRow(`SELECT id FROM missions WHERE project_id=? AND status IN ('running','waiting','paused')
 ORDER BY activity_revision DESC,id DESC LIMIT 1`, project).Scan(&other)
			if err == nil {
				featured = other
				value, err := weightedPercent(tx, other)
				if err != nil {
					return err
				}
				e.Featured = &missionCard{Title: fmt.Sprintf("Mission #%d", other), Percent: value}
			} else if err != sql.ErrNoRows {
				return err
			}
		}
		var mode string
		if err := tx.QueryRow("SELECT mode FROM missions WHERE id=?", featured).Scan(&mode); err != nil {
			return err
		}
		if mode == continuous {
			e.Featured = &missionCard{Clear: true}
		}
	}
	raw, err := json.Marshal(e)
	if err != nil {
		return err
	}
	res, err := tx.Exec("INSERT INTO mission_outbox(project_id,topic,payload) VALUES(?,?,?)", project, topic, string(raw))
	if err != nil {
		return err
	}
	revision, err := res.LastInsertId()
	if err != nil {
		return err
	}
	if topic != "mission.progress" && topic != "mission.state_changed" && topic != "mission.created" && topic != "mission.draft_updated" {
		return nil
	}
	_, err = tx.Exec("UPDATE missions SET activity_revision=? WHERE id=?", revision, id)
	return err
}

type publisher interface {
	PublishAppEvent(projectID, eventID, topic string, data any) error
}

// Read one committed row at a time. Never hold a SQLite connection during
// HTTP delivery. A lost acknowledgement replays the same ID and snapshot.
func (s *store) publishNext(bus publisher) (bool, error) {
	var project, topic, raw string
	var revision int64
	err := s.db.QueryRow("SELECT revision,project_id,topic,payload FROM mission_outbox ORDER BY revision LIMIT 1").Scan(&revision, &project, &topic, &raw)
	if err == sql.ErrNoRows {
		return false, nil
	}
	if err != nil {
		return false, err
	}
	var e missionEvent
	if err = json.Unmarshal([]byte(raw), &e); err != nil {
		return false, err
	}
	e.Revision = revision
	if err = bus.PublishAppEvent(project, fmt.Sprintf("missions-%d", revision), topic, e); err != nil {
		return false, err
	}
	_, err = s.db.Exec("DELETE FROM mission_outbox WHERE revision=?", revision)
	return true, err
}

func (s *store) notifyPublisher() {
	select {
	case s.wake <- struct{}{}:
	default:
	}
}

func (s *store) startPublisher(ctx *sdk.AppCtx) func() {
	bus := ctx.EventBusAPI()
	if bus == nil {
		return nil
	}
	s.wake = make(chan struct{}, 1)
	stop, done := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(done)
		for {
			select {
			case <-stop:
				return
			default:
			}
			sent, err := s.publishNext(bus)
			if err != nil {
				ctx.Logger().Warn("Mission event delivery pending", "error", err)
				select {
				case <-stop:
					return
				case <-time.After(5 * time.Second):
				}
			} else if !sent {
				select {
				case <-stop:
					return
				case <-s.wake:
				}
			}
		}
	}()
	return func() { close(stop); <-done }
}
