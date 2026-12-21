package main

import (
	"bytes"
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"sort"
	"time"

	sdk "github.com/apteva/app-sdk"
	rules "github.com/apteva/apps/mcp/strategies/internal/ruleengine"
	"github.com/google/uuid"
)

type gridConfig struct {
	Grid  map[string][]float64 `json:"grid"`
	Train int                  `json:"train_days"`
	Test  int                  `json:"test_days"`
	Folds int                  `json:"folds"`
}

type gridScore struct {
	Params   map[string]float64 `json:"params"`
	Return   float64            `json:"return_pct"`
	Drawdown float64            `json:"drawdown_pct"`
	Fills    int                `json:"fills"`
}
type gridFold struct {
	Start    string      `json:"train_start"`
	Cut      string      `json:"test_start"`
	End      string      `json:"test_end"`
	Scores   []gridScore `json:"training"`
	Winner   gridScore   `json:"test"`
	Baseline gridScore   `json:"baseline"`
}
type gridReport struct {
	Config gridConfig `json:"config"`
	Hash   string     `json:"source_sha256"`
	Folds  []gridFold `json:"windows,omitempty"`
	Return float64    `json:"return_pct"`
	Fixed  float64    `json:"fixed_pct"`
	Error  string     `json:"error,omitempty"`
}

// Always include the original settings. Ties on training return prefer them.
func (c gridConfig) plan(b rules.PaperBook) ([]map[string]float64, int, error) {
	p := b.Spec.Python
	if b.Mode != "history" || b.Status != "completed" || p == nil || b.Hash == "" {
		return nil, 0, errors.New("select a completed Python backtest")
	}
	if c.Train < 2 || c.Train > 2200 || c.Test < 2 || c.Test > 2200 || c.Folds < 1 || c.Folds > 12 || len(c.Grid) == 0 || len(c.Grid) > 8 {
		return nil, 0, errors.New("use 1–8 grid keys, 1–12 folds and at least two days per window")
	}
	days := c.Train + c.Test*c.Folds
	if int(b.End.Sub(b.Start)/(4*time.Hour)) < days*6+p.Window-1 {
		return nil, 0, errors.New("history must cover training, all test days and initial lookback")
	}
	keys := make([]string, 0, len(c.Grid))
	for k, values := range c.Grid {
		if _, ok := p.Params[k]; !ok || len(values) == 0 || len(values) > 24 {
			return nil, 0, errors.New("unknown or empty grid parameter")
		}
		keys = append(keys, k)
	}
	sort.Strings(keys)
	variants := []map[string]float64{p.Params}
	for _, k := range keys {
		var next []map[string]float64
		for _, v := range variants {
			for _, n := range c.Grid[k] {
				if len(next) >= 24 || !finite(n) {
					return nil, 0, errors.New("maximum 24 finite grid combinations")
				}
				m := maps.Clone(v)
				m[k] = n
				next = append(next, m)
			}
		}
		variants = next
	}
	out := []map[string]float64{p.Params}
	for _, v := range variants {
		if !maps.Equal(v, p.Params) {
			out = append(out, v)
		}
	}
	if len(out) == 1 || (c.Train*len(out)+2*c.Test)*c.Folds > 15000 {
		return nil, 0, errors.New("vary at least one setting and stay within 15,000 candidate days")
	}
	return out, days, nil
}

func pythonStudyAction(app *sdk.AppCtx, pid string, args map[string]any) (any, error) {
	db := app.AppDB()
	if strArg(args, "action") == "python_studies" {
		rows, err := db.Query("SELECT id,book,version,status,report,created_at FROM python_studies WHERE project=? ORDER BY rowid DESC LIMIT 10", pid)
		if err != nil {
			return nil, err
		}
		defer rows.Close()
		list := []map[string]any{}
		for rows.Next() {
			var id, book, v, status, report, created string
			if err := rows.Scan(&id, &book, &v, &status, &report, &created); err != nil {
				return nil, err
			}
			list = append(list, map[string]any{"id": id, "book": book, "version": v, "status": status, "report": json.RawMessage(report), "created_at": created})
		}
		return map[string]any{"studies": list}, rows.Err()
	}
	var report gridReport
	raw, err := json.Marshal(args["config"])
	if err != nil {
		return nil, err
	}
	dec := json.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err = dec.Decode(&report.Config); err != nil {
		return nil, err
	}
	book := strArg(args, "book")
	var response struct{ State rules.PaperBook }
	if err = callTrading(app, "hedge_sync", map[string]any{"_project_id": pid, "action": "get", "book": book}, &response); err != nil {
		return nil, err
	}
	b := response.State
	if _, _, err = report.Config.plan(b); err != nil {
		return nil, err
	}
	report.Hash = b.Hash
	raw, err = json.Marshal(report)
	if err != nil {
		return nil, err
	}
	id := uuid.NewString()
	result, err := db.Exec("INSERT INTO python_studies(project,id,book,version,status,report) SELECT ?,?,?,?,'queued',? WHERE (SELECT COUNT(*) FROM python_studies WHERE project=? AND status IN ('queued','running')) < 4", pid, id, book, b.Spec.Python.Version, string(raw), pid)
	if err != nil {
		return nil, err
	}
	if n, _ := result.RowsAffected(); n != 1 {
		return nil, errors.New("study queue full")
	}
	return map[string]any{"id": id, "status": "queued"}, nil
}

// A separate worker keeps expensive searches off the forward scheduler.
func pythonStudyTick(ctx context.Context, app *sdk.AppCtx) error {
	if sdk.CurrentEnvironmentID() != "" {
		return nil
	}
	pid, err := resolveProjectFromArgs(nil)
	if err != nil {
		return nil
	}
	db := app.AppDB()
	var id, book, version, raw string
	err = db.QueryRow("UPDATE python_studies SET status='running' WHERE rowid=(SELECT rowid FROM python_studies WHERE project=? AND status='queued' ORDER BY rowid LIMIT 1) RETURNING id,book,version,report", pid).Scan(&id, &book, &version, &raw)
	if errors.Is(err, sql.ErrNoRows) {
		return nil
	}
	if err != nil {
		return err
	}
	var report gridReport
	ctx, cancel := context.WithTimeout(ctx, 10*time.Minute)
	defer cancel()
	run := func() error {
		if err := json.Unmarshal([]byte(raw), &report); err != nil {
			return err
		}
		src, err := pythonSource(db, pid, version)
		if err != nil {
			return err
		}
		rpc := func(action string, after int64, out any) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			return callTrading(app, "hedge_sync", map[string]any{"_project_id": pid, "action": action, "book": book, "sha256": report.Hash, "after": after}, out)
		}
		var x struct{ State rules.PaperBook }
		if err := rpc("get", 0, &x); err != nil {
			return err
		}
		b := x.State
		if b.Hash != report.Hash || b.Spec.Python == nil || b.Spec.Python.Version != version {
			return errors.New("source book or version changed")
		}
		_, days, err := report.Config.plan(b)
		if err != nil {
			return err
		}
		after := b.End.Add(-24*time.Hour*time.Duration(days) - 4*time.Hour*time.Duration(b.Spec.Python.Window)).Unix()
		var frames []rules.PaperFrame
		for after < b.End.Unix() {
			var page struct {
				Data  []byte
				After int64
			}
			if err := rpc("paper_frames", after, &page); err != nil {
				return err
			}
			fs, err := rules.DecodePaperFrames(page.Data)
			if err != nil {
				return err
			}
			if len(fs) == 0 || len(fs) > 96 || page.After != after+int64(len(fs))*14400 || page.After > b.End.Unix() {
				return errors.New("invalid captured history page")
			}
			frames = append(frames, fs...)
			after = page.After
		}
		return report.evaluate(ctx, b, src, frames)
	}
	status := "completed"
	if err := run(); err != nil {
		status = "failed"
		report.Error = err.Error()
	}
	data, err := json.Marshal(report)
	if err != nil {
		return err
	}
	_, err = db.Exec("UPDATE python_studies SET status=?,report=? WHERE project=? AND id=?", status, string(data), pid, id)
	return err
}

func (r *gridReport) evaluate(ctx context.Context, b rules.PaperBook, source string, frames []rules.PaperFrame) error {
	cfg := r.Config
	variants, days, err := cfg.plan(b)
	if err != nil {
		return err
	}
	w := b.Spec.Python.Window
	if len(frames) != days*6+w || !frames[len(frames)-1].At.Equal(b.End) {
		return errors.New("incomplete study observations")
	}
	score := func(start, length int, params map[string]float64) (gridScore, error) {
		s := b.Spec
		p := *s.Python
		p.Params = params
		s.Python = &p
		// Each test starts flat, with its own past-only lookback, and exits at the boundary.
		result, _, err := rules.PythonReplay(ctx, source, s, frames[start*6:(start+length)*6+w])
		if err != nil {
			return gridScore{}, err
		}
		if result.Status != "completed" {
			return gridScore{}, fmt.Errorf("candidate ended %s", result.Status)
		}
		return gridScore{Params: params, Return: 100 * (result.Equity/s.Capital - 1), Drawdown: result.DD, Fills: result.Fills}, nil
	}
	oos, base := 1., 1.
	date := func(day int) string { return frames[day*6+w-1].At.Format(time.DateOnly) }
	for i := 0; i < cfg.Folds; i++ {
		start := i * cfg.Test
		cut := start + cfg.Train
		f := gridFold{Start: date(start), Cut: date(cut), End: date(cut + cfg.Test)}
		for _, v := range variants {
			training, err := score(start, cfg.Train, v)
			if err != nil {
				return err
			}
			f.Scores = append(f.Scores, training)
		}
		sort.SliceStable(f.Scores, func(a, b int) bool { return f.Scores[a].Return > f.Scores[b].Return })
		if f.Winner, err = score(cut, cfg.Test, f.Scores[0].Params); err != nil {
			return err
		}
		if f.Baseline, err = score(cut, cfg.Test, b.Spec.Python.Params); err != nil {
			return err
		}
		oos *= 1 + f.Winner.Return/100
		base *= 1 + f.Baseline.Return/100
		r.Folds = append(r.Folds, f)
	}
	r.Return, r.Fixed = 100*(oos-1), 100*(base-1)
	return nil
}
