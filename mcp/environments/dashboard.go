package main

// Summaries are projected inside SQLite so polling never materializes full
// transcripts, telemetry or recordings in Go. The legacy list stays intact.
type voiceSummary struct {
	ID         string `json:"id"`
	Status     string `json:"status"`
	Goal       string `json:"caller_goal"`
	DurationMS int64  `json:"duration_ms"`
}
type voicePage struct {
	Items []voiceSummary `json:"items"`
	Next  string         `json:"next,omitempty"`
}

const voicePageSize = 25
const protocolWindowSize = 100

func (s store) voiceSummaryPage(runID, before string) (voicePage, error) {
	page := voicePage{Items: []voiceSummary{}}
	query := `SELECT id,status,COALESCE(substr(json_extract(spec_json,'$.caller_goal'),1,256),''),
        COALESCE(json_extract(result_json,'$.metrics.duration_ms'),0)
        FROM environment_voice_calls WHERE run_id=?`
	args := []any{runID}
	if before != "" {
		query += ` AND (created_at,id)<(SELECT created_at,id FROM environment_voice_calls WHERE run_id=? AND id=?)`
		args = append(args, runID, before)
	}
	query += ` ORDER BY created_at DESC,id DESC LIMIT ?`
	rows, err := s.db.Query(query, append(args, voicePageSize+1)...)
	if err != nil {
		return page, err
	}
	defer rows.Close()
	for rows.Next() {
		if len(page.Items) == voicePageSize {
			page.Next = page.Items[voicePageSize-1].ID
			break
		}
		var item voiceSummary
		if err := rows.Scan(&item.ID, &item.Status, &item.Goal, &item.DurationMS); err != nil {
			return page, err
		}
		page.Items = append(page.Items, item)
	}
	return page, rows.Err()
}

// Start at the most recent window. Read forward after that so bursts can
// drain across multiple requests without skipping intervening events.
func (s store) protocolWindow(runID, fixtureID string, after int64) ([]ProtocolFixtureEvent, error) {
	const query = `SELECT id,run_id,fixture_id,call_id,type,direction,data_json,created_at
        FROM environment_protocol_events WHERE run_id=? AND fixture_id=?`
	if after == 0 {
		return s.queryProtocolEvents("SELECT * FROM ("+query+" ORDER BY id DESC LIMIT ?) ORDER BY id", runID, fixtureID, protocolWindowSize)
	}
	return s.queryProtocolEvents(query+" AND id>? ORDER BY id LIMIT ?", runID, fixtureID, after, protocolWindowSize)
}
