package main

import (
	"context"
	"database/sql"
	"embed"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
	rules "github.com/apteva/apps/mcp/strategies/internal/ruleengine"
)

//go:embed python_examples/*.py python_examples/examples.json
var pythonExamples embed.FS

func pythonTemplates() ([]map[string]any, error) {
	raw, err := pythonExamples.ReadFile("python_examples/examples.json")
	if err != nil {
		return nil, err
	}
	var list []map[string]any
	if err = json.Unmarshal(raw, &list); err != nil {
		return nil, err
	}
	for _, ex := range list {
		name := ex["file"].(string)
		code, err := pythonExamples.ReadFile("python_examples/" + name + ".py")
		if err != nil {
			return nil, err
		}
		if name != "basic" {
			factors, err := pythonExamples.ReadFile("python_examples/factors.py")
			if err != nil {
				return nil, err
			}
			code = append(factors, code...)
		}
		ex["source"] = string(code)
		ex["version"] = rules.PythonVersion(string(code))
		ex["delay_bars"] = 1
	}
	return list, nil
}

func pythonSource(db *sql.DB, pid, version string) (string, error) {
	var src string
	if err := db.QueryRow("SELECT source FROM python_versions WHERE project=? AND version=? LIMIT 1", pid, version).Scan(&src); err != nil {
		return "", errors.New("save the matching Python source version in this project first")
	}
	if rules.PythonVersion(src) != version {
		return "", errors.New("incompatible Python runner or version")
	}
	return src, nil
}

var pythonChecks = make(chan struct{}, 2)

func savePython(ctx context.Context, db *sql.DB, pid string, args map[string]any) (any, error) {
	name := strings.TrimSpace(strArg(args, "name"))
	src, _ := args["source"].(string)
	if name == "" || len(name) > 100 {
		return nil, errors.New("give this program a name of 1–100 bytes")
	}
	select {
	case pythonChecks <- struct{}{}:
		defer func() { <-pythonChecks }()
	default:
		return nil, errors.New("another Python check is running")
	}
	version := rules.PythonVersion(src)
	data := map[string]any{"window": args["window"], "delay_bars": args["delay_bars"], "params": args["params"], "version": version}
	spec, _ := hedgeTemplate(map[string]any{"symbols": []string{"BTCUSDT"}, "spec": map[string]any{"capital": 10000, "gross": 1, "policy": "rank", "ranking": map[string]any{}, "python": data}})
	if _, _, err := rules.CompilePortfolio(spec); err != nil {
		return nil, err
	}
	ctx, cancel := context.WithTimeout(ctx, 6*time.Second)
	defer cancel()
	py, err := rules.ValidatePython(ctx, src)
	if err != nil {
		return nil, err
	}
	raw, _ := json.Marshal(data)
	_, err = db.ExecContext(ctx, "INSERT OR IGNORE INTO python_versions(project,version,name,source,interpreter,defaults_json) VALUES(?,?,?,?,?,?)", pid, version, name, src, py, string(raw))
	return map[string]any{"version": version, "interpreter": py, "name": name}, err
}

func pythonLibrary(db *sql.DB, pid string) (any, error) {
	templates, err := pythonTemplates()
	if err != nil {
		return nil, err
	}
	rows, err := db.Query("SELECT name,version,source,interpreter,defaults_json,created_at FROM python_versions WHERE project=? ORDER BY rowid DESC LIMIT 50", pid)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	list := []map[string]any{}
	for rows.Next() {
		var name, v, source, interp, config, created string
		if err := rows.Scan(&name, &v, &source, &interp, &config, &created); err != nil {
			return nil, err
		}
		var a map[string]any
		if err := json.Unmarshal([]byte(config), &a); err != nil {
			return nil, err
		}
		a["name"], a["source"], a["version"], a["interpreter"], a["created_at"] = name, source, v, interp, created
		list = append(list, a)
	}
	return map[string]any{"examples": templates, "saved": list}, rows.Err()
}

func checkPythonSpec(app *sdk.AppCtx, pid string, s map[string]any) error {
	p, ok := s["python"].(map[string]any)
	if !ok {
		return nil
	}
	if app == nil || app.AppDB() == nil {
		return fmt.Errorf("Python requires the project library")
	}
	_, err := pythonSource(app.AppDB(), pid, strArg(p, "version"))
	return err
}
