package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"regexp"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// Public models are gateway-owned names such as "text-fast" that resolve to
// an ordered list of provider routes. Callers never need a provider prefix,
// and operators can re-point a name without touching clients. Pricing is not
// part of a public model; that belongs to billing.

type PublicModel struct {
	ID          int64           `json:"id"`
	ProjectID   string          `json:"project_id"`
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Routes      []FallbackRoute `json:"routes"`
	// ContextWindow and InputModalities describe the model to callers in
	// /v1/models. Zero / empty: taken from the routes' provider catalog.
	ContextWindow   int64    `json:"context_window,omitempty"`
	InputModalities []string `json:"input_modalities,omitempty"`
	Enabled         bool     `json:"enabled"`
	CreatedAt       string   `json:"created_at,omitempty"`
	UpdatedAt       string   `json:"updated_at,omitempty"`
}

var publicModelName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9._:-]{0,63}$`)

func dbPublicModelUpsert(db *sql.DB, projectID string, args map[string]any) (*PublicModel, error) {
	return savePublicModel(db, projectID, args, false)
}

var errModelNameTaken = errors.New("this public model name already exists")

func savePublicModel(db *sql.DB, projectID string, args map[string]any, createOnly bool) (*PublicModel, error) {
	if strings.TrimSpace(projectID) == "" {
		return nil, errors.New("project_id is required")
	}
	name := strings.TrimSpace(strArg(args, "name"))
	if !publicModelName.MatchString(name) {
		return nil, errors.New("name must be 1-64 letters, digits, '.', '_', ':' or '-' and cannot contain '/'")
	}
	var routes []FallbackRoute
	raw := jsonFromAny(args["routes"])
	if len(raw) == 0 {
		return nil, errors.New("routes is required")
	}
	if err := json.Unmarshal(raw, &routes); err != nil {
		return nil, errors.New("routes must be an array of {provider, model}")
	}
	if len(routes) == 0 {
		return nil, errors.New("routes must contain at least one route")
	}
	for i := range routes {
		model := strings.TrimSpace(routes[i].Model)
		provider := normalizeProvider(firstNonEmpty(routes[i].Provider, providerFromModel(model)))
		if model == "" || provider == "" {
			return nil, fmt.Errorf("route %d needs a provider or a provider-prefixed model", i+1)
		}
		workerModel := strings.TrimSpace(routes[i].WorkerModel)
		if provider == "compute" {
			if !computeTargetName.MatchString(upstreamModel(provider, model)) {
				return nil, errors.New("invalid Compute target name")
			}
		} else if workerModel != "" {
			return nil, errors.New("worker_model requires a Compute route")
		}
		routes[i] = FallbackRoute{Provider: provider, Model: gatewayModelID(provider, model), WorkerModel: workerModel}
	}
	enabled := true
	if _, ok := args["enabled"]; ok {
		enabled = boolArg(args, "enabled")
	}
	// Omitted context_window / input_modalities keep what was saved before.
	existing, err := dbPublicModelGet(db, projectID, name, false)
	if err != nil {
		return nil, err
	}
	var contextWindow int64
	var modalities []string
	if existing != nil {
		contextWindow, modalities = existing.ContextWindow, existing.InputModalities
	}
	if v, ok := args["context_window"]; ok {
		contextWindow = int64FromAny(v)
		if contextWindow < 0 {
			return nil, errors.New("context_window must be zero or positive")
		}
	}
	if v, ok := args["input_modalities"]; ok {
		modalities = nil
		if v != nil {
			if err := json.Unmarshal(jsonFromAny(v), &modalities); err != nil {
				return nil, errors.New("input_modalities must be an array such as [\"text\", \"image\"]")
			}
		}
		for _, m := range modalities {
			switch m {
			case "text", "image", "audio", "video", "file":
			default:
				return nil, fmt.Errorf("unknown input modality %q", m)
			}
		}
	}
	routesJSON, _ := json.Marshal(routes)
	modalitiesJSON, _ := json.Marshal(nonNilStrings(modalities))
	query := `INSERT INTO public_models (project_id, name, description, routes_json, enabled, context_window, input_modalities_json, updated_at)
		VALUES (?, ?, ?, ?, ?, ?, ?, CURRENT_TIMESTAMP) ON CONFLICT(project_id, name) `
	if createOnly {
		query += "DO NOTHING"
	} else {
		query += `DO UPDATE SET
			description=excluded.description, routes_json=excluded.routes_json,
			enabled=excluded.enabled, context_window=excluded.context_window,
			input_modalities_json=excluded.input_modalities_json, updated_at=CURRENT_TIMESTAMP`
	}
	res, err := db.Exec(query,
		projectID, name, strArg(args, "description"), string(routesJSON), boolToInt(enabled), contextWindow, string(modalitiesJSON))
	if err != nil {
		return nil, err
	}
	if createOnly {
		rows, err := res.RowsAffected()
		if err != nil {
			return nil, err
		}
		if rows == 0 {
			return nil, errModelNameTaken
		}
	}
	return dbPublicModelGet(db, projectID, name, false)
}

func dbPublicModelGet(db *sql.DB, projectID, name string, enabledOnly bool) (*PublicModel, error) {
	query := `SELECT id, project_id, name, description, routes_json, enabled, COALESCE(context_window,0), COALESCE(input_modalities_json,'[]'), COALESCE(created_at,''), COALESCE(updated_at,'')
		FROM public_models WHERE project_id=? AND name=?`
	if enabledOnly {
		query += ` AND enabled=1`
	}
	pm, err := scanPublicModel(db.QueryRow(query, projectID, name))
	if err == sql.ErrNoRows {
		return nil, nil
	}
	return pm, err
}

func dbPublicModelsList(db *sql.DB, projectID string, enabledOnly bool) ([]PublicModel, error) {
	query := `SELECT id, project_id, name, description, routes_json, enabled, COALESCE(context_window,0), COALESCE(input_modalities_json,'[]'), COALESCE(created_at,''), COALESCE(updated_at,'')
		FROM public_models WHERE project_id=?`
	if enabledOnly {
		query += ` AND enabled=1`
	}
	rows, err := db.Query(query+` ORDER BY name`, projectID)
	if err != nil {
		return nil, err
	}
	defer rows.Close()
	out := []PublicModel{}
	for rows.Next() {
		pm, err := scanPublicModel(rows)
		if err != nil {
			return nil, err
		}
		out = append(out, *pm)
	}
	return out, rows.Err()
}

func dbPublicModelDelete(db *sql.DB, projectID, name string) (bool, error) {
	res, err := db.Exec(`DELETE FROM public_models WHERE project_id=? AND name=?`, projectID, strings.TrimSpace(name))
	if err != nil {
		return false, err
	}
	n, _ := res.RowsAffected()
	return n > 0, nil
}

func scanPublicModel(row interface{ Scan(...any) error }) (*PublicModel, error) {
	var pm PublicModel
	var routes, modalities string
	var enabled int
	if err := row.Scan(&pm.ID, &pm.ProjectID, &pm.Name, &pm.Description, &routes, &enabled, &pm.ContextWindow, &modalities, &pm.CreatedAt, &pm.UpdatedAt); err != nil {
		return nil, err
	}
	_ = json.Unmarshal([]byte(modalities), &pm.InputModalities)
	if len(pm.InputModalities) == 0 {
		pm.InputModalities = nil
	}
	pm.Enabled = enabled != 0
	if err := json.Unmarshal([]byte(routes), &pm.Routes); err != nil {
		return nil, fmt.Errorf("public model %s has invalid routes: %w", pm.Name, err)
	}
	return &pm, nil
}

// publicModelAllowed checks the caller-facing name against policy. The
// routes behind it are checked separately, ignoring allowed_models, so a
// policy can grant "text-fast" without listing every provider model.
func publicModelAllowed(policies []*Policy, name string) error {
	for _, pol := range policies {
		if pol == nil {
			continue
		}
		if pol.Disabled {
			return forbiddenError("access disabled by policy")
		}
		if len(pol.AllowedModels) > 0 && !matchesAny(pol.AllowedModels, name) {
			return forbiddenError("model not allowed by policy")
		}
		if matchesAny(pol.BlockedModels, name) {
			return forbiddenError("model blocked by policy")
		}
	}
	return nil
}

func (a *App) toolPublicModelsList(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	rows, err := dbPublicModelsList(ctx.AppDB(), projectFromArgs(args), false)
	if err != nil {
		return nil, err
	}
	return map[string]any{"public_models": rows}, nil
}

func (a *App) toolPublicModelUpsert(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	pm, err := dbPublicModelUpsert(ctx.AppDB(), projectFromArgs(args), args)
	if err != nil {
		return nil, err
	}
	return map[string]any{"public_model": pm}, nil
}

func (a *App) toolPublicModelDelete(ctx *sdk.AppCtx, args map[string]any) (any, error) {
	deleted, err := dbPublicModelDelete(ctx.AppDB(), projectFromArgs(args), strArg(args, "name"))
	if err != nil {
		return nil, err
	}
	return map[string]any{"deleted": deleted}, nil
}

func (a *App) handlePublicModels(w http.ResponseWriter, r *http.Request) {
	db := globalCtx.AppDB()
	projectID := projectFromRequest(r)
	switch r.Method {
	case http.MethodGet:
		rows, err := dbPublicModelsList(db, projectID, false)
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"public_models": rows})
	case http.MethodPost, http.MethodPut:
		var args map[string]any
		if err := json.NewDecoder(r.Body).Decode(&args); err != nil {
			http.Error(w, "invalid json", http.StatusBadRequest)
			return
		}
		pm, err := savePublicModel(db, projectID, args, r.Header.Get("If-None-Match") == "*")
		if errors.Is(err, errModelNameTaken) {
			http.Error(w, err.Error(), http.StatusPreconditionFailed)
			return
		}
		if err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		writeJSON(w, map[string]any{"public_model": pm})
	case http.MethodDelete:
		deleted, err := dbPublicModelDelete(db, projectID, r.URL.Query().Get("name"))
		if err != nil {
			http.Error(w, err.Error(), http.StatusInternalServerError)
			return
		}
		writeJSON(w, map[string]any{"deleted": deleted})
	default:
		http.Error(w, "method not allowed", http.StatusMethodNotAllowed)
	}
}

func nonNilStrings(v []string) []string {
	if v == nil {
		return []string{}
	}
	return v
}

// v0.6.5: what a public model tells callers about itself.
func ensurePublicModelInfoSchema(tx *sql.Tx) error {
	for _, col := range []struct{ name, decl string }{
		{"context_window", `INTEGER NOT NULL DEFAULT 0`},
		{"input_modalities_json", `TEXT NOT NULL DEFAULT '[]'`},
	} {
		has, err := txTableHasColumn(tx, "public_models", col.name)
		if err != nil {
			return err
		}
		if !has {
			if _, err := tx.Exec(`ALTER TABLE public_models ADD COLUMN ` + col.name + ` ` + col.decl); err != nil {
				return err
			}
		}
	}
	return nil
}

// publicModelInfo is what /v1/models says about a public model: its own
// context_window and input_modalities when set, otherwise what every route's
// provider catalog entry agrees on (the smallest context window; the input
// types all routes accept), since a fallback may serve any request. Unknown
// stays absent rather than guessed.
func publicModelInfo(pm PublicModel, catalog map[string]ProviderModel) map[string]any {
	out := map[string]any{"id": pm.Name, "object": "model", "owned_by": "gateway", "description": pm.Description}
	contextWindow := pm.ContextWindow
	modalities := pm.InputModalities
	if contextWindow == 0 || len(modalities) == 0 {
		var minContext int64
		var common map[string]bool
		knownContext, knownModalities := true, true
		for _, route := range pm.Routes {
			entry, ok := catalog[route.Model]
			if !ok || entry.ContextWindow <= 0 {
				knownContext = false
			} else if minContext == 0 || entry.ContextWindow < minContext {
				minContext = entry.ContextWindow
			}
			var routeModalities []string
			if ok {
				_ = json.Unmarshal(entry.InputModalities, &routeModalities)
			}
			if len(routeModalities) == 0 {
				knownModalities = false
				continue
			}
			set := map[string]bool{}
			for _, m := range routeModalities {
				if common == nil || common[m] {
					set[m] = true
				}
			}
			common = set
		}
		if contextWindow == 0 && knownContext && len(pm.Routes) > 0 {
			contextWindow = minContext
		}
		if len(modalities) == 0 && knownModalities && len(common) > 0 {
			for _, m := range []string{"text", "image", "audio", "video", "file"} {
				if common[m] {
					modalities = append(modalities, m)
				}
			}
		}
	}
	if contextWindow > 0 {
		out["context_window"] = contextWindow
	}
	if len(modalities) > 0 {
		out["input_modalities"] = modalities
		out["output_modalities"] = []string{"text"}
	}
	return out
}
