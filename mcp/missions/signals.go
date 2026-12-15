package main

import (
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"time"

	sdk "github.com/apteva/app-sdk"
)

type ReviewEvent struct {
	Source int64  `json:"source_install_id"`
	Topic  string `json:"topic"`
}

var exactTopic = regexp.MustCompile(`^[a-zA-Z0-9_-]+(\.[a-zA-Z0-9_-]+)*$`)

func validateEvents(events []ReviewEvent) error {
	if len(events) > 8 {
		return errors.New("choose at most eight business events")
	}
	seen := map[ReviewEvent]bool{}
	for _, e := range events {
		if e.Source <= 0 || len(e.Topic) > 160 || !exactTopic.MatchString(e.Topic) || seen[e] {
			return errors.New("each event needs a unique source install and exact topic")
		}
		seen[e] = true
	}
	return nil
}

// Keep subscription revisions independent from the agreement. A pause and
// resume invalidate previously queued deliveries even on the same agreement.
func syncTargets(tx *sql.Tx, id int64) error {
	if _, err := tx.Exec("UPDATE mission_subscriptions SET enabled=0,revision=revision+1,synced=0 WHERE mission_id=? AND enabled=1", id); err != nil {
		return err
	}
	_, err := tx.Exec(`INSERT INTO mission_subscriptions(mission_id,slot,source,topic,revision,enabled)
 SELECT m.id,e.key,e.value->>'$.source_install_id',e.value->>'$.topic',1,1
 FROM missions m,json_each(m.plan,'$.review_policy.events') e
 WHERE m.id=? AND m.mode='continuous' AND m.status='running'
 ON CONFLICT(mission_id,slot) DO UPDATE SET source=excluded.source,topic=excluded.topic,enabled=1,revision=mission_subscriptions.revision+1,synced=0`, id)
	return err
}
func (a *App) flushSubscriptions(app *sdk.AppCtx) {
	bus := app.EventBusAPI()
	if bus == nil {
		return
	}
	a.subscriptions.Lock()
	defer a.subscriptions.Unlock()
	rows, err := a.store.db.Query(`SELECT m.project_id,m.id,s.slot,s.source,s.topic,s.revision,s.enabled FROM mission_subscriptions s JOIN missions m ON m.id=s.mission_id WHERE s.synced=0`)
	if err != nil {
		app.Logger().Warn("read event subscriptions", "error", err)
		return
	}
	type binding struct {
		sdk.AppEventSubscription
		id, slot int64
	}
	var batch []binding
	for rows.Next() {
		var b binding
		if err = rows.Scan(&b.ProjectID, &b.id, &b.slot, &b.SourceInstallID, &b.Topic, &b.Revision, &b.Enabled); err != nil {
			rows.Close()
			app.Logger().Warn("read subscription", "error", err)
			return
		}
		b.Key = fmt.Sprintf("mission.%d.%d", b.id, b.slot)
		batch = append(batch, b)
	}
	rows.Close()
	if err = rows.Err(); err != nil {
		app.Logger().Warn("read subscriptions", "error", err)
		return
	}
	for _, b := range batch {
		if err = bus.PutAppEventSubscription(b.AppEventSubscription); err != nil {
			app.Logger().Warn("business event subscription pending", "mission", b.id, "error", err)
			continue
		}
		if _, err = a.store.db.Exec("UPDATE mission_subscriptions SET synced=1 WHERE mission_id=? AND slot=? AND revision=?", b.id, b.slot, b.Revision); err != nil {
			app.Logger().Warn("record subscription", "error", err)
		}
	}
}

// Treat the event as a reason to check authorized sources. Never hand source
// payloads to a model or change verified health from a notification.
func (a *App) businessEvent(app *sdk.AppCtx, e sdk.Event) error {
	if e.Name() != sdk.AppBusDeliveryEvent || e.DeliveryID == "" || e.ProjectID == "" || e.SourceInstallID <= 0 || a.ctx.CurrentProject() != "" && a.ctx.CurrentProject() != e.ProjectID {
		return errors.New("trusted project delivery required")
	}
	key, eventID, topic := str(e.Data, "subscription_key"), str(e.Data, "event_id"), str(e.Data, "topic")
	revision, ok := num(e.Data, "revision")
	if !ok || eventID == "" || revision <= 0 {
		return errors.New("missing delivery identity")
	}
	a.watching.Lock()
	defer a.watching.Unlock()
	var id int64
	err := a.store.db.QueryRow(`SELECT m.id FROM mission_subscriptions s JOIN missions m ON m.id=s.mission_id
 WHERE m.project_id=? AND m.status='running' AND s.enabled=1 AND 'mission.'||s.mission_id||'.'||s.slot=? AND s.source=? AND s.topic=? AND s.revision=?`, e.ProjectID, key, e.SourceInstallID, topic, revision).Scan(&id)
	if err == sql.ErrNoRows {
		return nil
	}
	if err != nil {
		return err
	}
	m, err := a.store.Get(e.ProjectID, id)
	if err != nil {
		return err
	}
	tx, err := a.store.db.Begin()
	if err != nil {
		return err
	}
	defer tx.Rollback()
	now := time.Now().UTC().Format(time.RFC3339)
	res, err := tx.Exec("INSERT OR IGNORE INTO mission_signals VALUES(?,?,?,?)", m.ID, e.SourceInstallID, eventID, now)
	if err != nil {
		return err
	}
	if count, err := res.RowsAffected(); err != nil || count == 0 {
		return err
	}
	if m.Signal != "" {
		return tx.Commit()
	}
	if _, err = tx.Exec(`UPDATE missions SET review_due=MIN(review_due,?),review_state=json_set(review_state,'$.pending_event',?) WHERE id=?`, now, topic, id); err != nil {
		return err
	}
	if _, err = tx.Exec("INSERT INTO mission_events(mission_id,kind,body,created_at) VALUES(?,'business_event',?,?)", id, "Review requested by "+topic, now); err != nil {
		return err
	}
	if err = queueEvent(tx, "mission.review_requested", missionEvent{MissionID: id}); err != nil {
		return err
	}
	if err = tx.Commit(); err != nil {
		return err
	}
	a.store.notifyPublisher()
	if m.Pending == nil && a.overLimit(app, m) == nil {
		a.tell(app.WithProject(e.ProjectID), m, m.LeadAgentID, "Business event "+topic+" requires a fresh review now. Read mission_get, verify the sources, assess once and preserve all future checkpoints. Never take action from an event alone.")
	}
	return nil
}

func (a *App) eventSources(w http.ResponseWriter, r *http.Request) {
	app, project, ok := a.project(w, r)
	if !ok {
		return
	}
	if r.Method != "GET" || !draftOperator(r, project) {
		http.Error(w, "operator required", 403)
		return
	}
	bus := app.EventBusAPI()
	if bus == nil {
		http.Error(w, "app events unavailable", 503)
		return
	}
	sources, err := bus.ListAppEventSources(project)
	if err != nil {
		http.Error(w, "event sources unavailable", 503)
		return
	}
	type choice struct {
		ReviewEvent
		App string `json:"app"`
	}
	available := []choice{}
	for _, s := range sources {
		for _, e := range s.Events {
			if exactTopic.MatchString(e.Name) {
				available = append(available, choice{ReviewEvent{s.InstallID, e.Name}, s.Name})
			}
		}
	}
	writeJSON(w, 200, available)
}
