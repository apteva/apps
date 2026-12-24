package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
)

func (a *App) requestCtx(r *http.Request) *sdk.AppCtx {
	ctx := a.ctx
	project := strings.TrimSpace(r.Header.Get("X-Apteva-Project-ID"))
	if project == "" {
		project = strings.TrimSpace(r.URL.Query().Get("project_id"))
	}
	if project != "" && ctx != nil {
		return ctx.WithProject(project)
	}
	return ctx
}
func (a *App) handleDesigns(w http.ResponseWriter, r *http.Request) {
	app := a.requestCtx(r)
	s, err := a.service(app)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	switch r.Method {
	case http.MethodGet:
		limit, _ := strconv.Atoi(r.URL.Query().Get("limit"))
		items, err := s.store.ListDesigns(s.project, r.URL.Query().Get("q"), r.URL.Query().Get("status"), limit)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"designs": items})
	case http.MethodPost:
		args, err := decodeArgs(r)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		result, err := a.toolDesignCreate(r.Context(), app, args)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		writeJSON(w, 201, result)
	default:
		writeMethodNotAllowed(w, http.MethodGet, http.MethodPost)
	}
}
func (a *App) handleDesign(w http.ResponseWriter, r *http.Request) {
	app := a.requestCtx(r)
	s, err := a.service(app)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	parts := splitPath(strings.TrimPrefix(r.URL.Path, "/api/designs/"))
	if len(parts) == 0 {
		writeJSONError(w, 404, "not found")
		return
	}
	id, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || id <= 0 {
		writeJSONError(w, 400, "invalid design id")
		return
	}
	action := ""
	if len(parts) > 1 {
		action = parts[1]
	}
	switch action {
	case "":
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w, http.MethodGet)
			return
		}
		d, err := s.store.GetDesign(s.project, id)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"design": d})
	case "archive":
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w, http.MethodPost)
			return
		}
		var body struct {
			Archived *bool `json:"archived"`
		}
		if err := decodeBody(r, &body); err != nil {
			writeHTTPError(w, err)
			return
		}
		archived := true
		if body.Archived != nil {
			archived = *body.Archived
		}
		d, err := s.store.ArchiveDesign(s.project, id, archived)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"design": d})
	case "revisions":
		if r.Method == http.MethodGet {
			items, err := s.store.ListRevisions(s.project, id)
			if err == nil && len(items) == 0 {
				_, err = s.store.GetDesign(s.project, id)
			}
			if err != nil {
				writeHTTPError(w, err)
				return
			}
			writeJSON(w, 200, map[string]any{"revisions": items})
			return
		}
		if r.Method == http.MethodPost {
			args, err := decodeArgs(r)
			if err != nil {
				writeHTTPError(w, err)
				return
			}
			args["design_id"] = id
			result, err := a.toolRevisionCreate(r.Context(), app, args)
			if err != nil {
				writeHTTPError(w, err)
				return
			}
			writeJSON(w, 201, result)
			return
		}
		writeMethodNotAllowed(w, http.MethodGet, http.MethodPost)
	case "operations":
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w, http.MethodPost)
			return
		}
		args, err := decodeArgs(r)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		args["design_id"] = id
		result, err := a.toolOperationsApply(r.Context(), app, args)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		writeJSON(w, 201, result)
	case "route-suggest":
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w, http.MethodPost)
			return
		}
		var body struct {
			RevisionID int64        `json:"revision_id"`
			Options    RouteOptions `json:"options"`
		}
		if err := decodeBody(r, &body); err != nil {
			writeHTTPError(w, err)
			return
		}
		plan, err := s.RouteSuggest(id, body.RevisionID, body.Options)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"plan": plan})
	case "route-apply":
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w, http.MethodPost)
			return
		}
		var body struct {
			RevisionID   int64        `json:"revision_id"`
			Options      RouteOptions `json:"options"`
			AllowPartial bool         `json:"allow_partial"`
			Note         string       `json:"note"`
		}
		if err := decodeBody(r, &body); err != nil {
			writeHTTPError(w, err)
			return
		}
		revision, plan, err := s.RouteApply(id, body.RevisionID, body.Options, body.Note, callerName(r.Context()), body.AllowPartial)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		writeJSON(w, 201, map[string]any{"revision": revision, "plan": plan})
	case "route-remove":
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w, http.MethodPost)
			return
		}
		var body struct {
			RevisionID int64    `json:"revision_id"`
			NetIDs     []string `json:"net_ids"`
			Note       string   `json:"note"`
		}
		if err := decodeBody(r, &body); err != nil {
			writeHTTPError(w, err)
			return
		}
		revision, err := s.RouteRemove(id, body.RevisionID, body.NetIDs, body.Note, callerName(r.Context()))
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		writeJSON(w, 201, map[string]any{"revision": revision})
	case "simulate":
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w, http.MethodPost)
			return
		}
		var body struct {
			RevisionID int64             `json:"revision_id"`
			Options    SimulationOptions `json:"options"`
		}
		if err := decodeBody(r, &body); err != nil {
			writeHTTPError(w, err)
			return
		}
		run, err := s.Simulate(id, body.RevisionID, body.Options)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		writeJSON(w, 201, run)
	case "firmware":
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w, http.MethodPost)
			return
		}
		var body struct {
			RevisionID int64           `json:"revision_id"`
			Options    FirmwareOptions `json:"options"`
		}
		if err := decodeBody(r, &body); err != nil {
			writeHTTPError(w, err)
			return
		}
		run, err := s.Firmware(id, body.RevisionID, body.Options)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		writeJSON(w, 201, run)
	case "wiring-validate":
		handleRevisionAction(w, r, func(revisionID int64) (any, error) { return s.WiringValidate(id, revisionID) })
	case "wiring-export":
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w, http.MethodPost)
			return
		}
		var body struct {
			RevisionID int64  `json:"revision_id"`
			Format     string `json:"format"`
		}
		if err := decodeBody(r, &body); err != nil {
			writeHTTPError(w, err)
			return
		}
		artifact, err := s.WiringExport(id, body.RevisionID, body.Format)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		writeJSON(w, 201, map[string]any{"artifact": artifact})
	case "wiring-simulate":
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w, http.MethodPost)
			return
		}
		var body struct {
			RevisionID int64  `json:"revision_id"`
			Source     string `json:"source"`
			Iterations int    `json:"iterations"`
		}
		if err := decodeBody(r, &body); err != nil {
			writeHTTPError(w, err)
			return
		}
		run, err := s.WiringSimulate(id, body.RevisionID, body.Source, body.Iterations)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		writeJSON(w, 201, run)
	case "mechanical":
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w, http.MethodGet)
			return
		}
		revisionID, err := queryRevisionID(r)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		envelope, validation, err := s.MechanicalGet(id, revisionID)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"envelope": envelope, "validation": validation})
	case "mechanical-validate":
		handleRevisionAction(w, r, func(revisionID int64) (any, error) { return s.MechanicalValidate(id, revisionID) })
	case "mechanical-preview":
		handleRevisionAction(w, r, func(revisionID int64) (any, error) { return s.MechanicalPreview(id, revisionID) })
	case "mechanical-export":
		handleRevisionAction(w, r, func(revisionID int64) (any, error) { return s.MechanicalExport(id, revisionID) })
	case "mechanical-solid":
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w, http.MethodPost)
			return
		}
		var body struct {
			RevisionID int64  `json:"revision_id"`
			Format     string `json:"format"`
		}
		if err := decodeBody(r, &body); err != nil {
			writeHTTPError(w, err)
			return
		}
		artifact, err := s.MechanicalSolidExport(id, body.RevisionID, body.Format)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		writeJSON(w, 201, artifact)
	case "validate":
		handleRevisionAction(w, r, func(revisionID int64) (any, error) { return s.Validate(id, revisionID) })
	case "render":
		handleRevisionAction(w, r, func(revisionID int64) (any, error) { return s.Render(id, revisionID) })
	case "bom":
		handleRevisionAction(w, r, func(revisionID int64) (any, error) { return s.BOM(id, revisionID) })
	case "manufacturing":
		handleRevisionAction(w, r, func(revisionID int64) (any, error) { return s.Manufacturing(id, revisionID) })
	case "manufacturing-verify":
		handleRevisionAction(w, r, func(revisionID int64) (any, error) { return s.VerifyManufacturing(id, revisionID) })
	case "kicad-export":
		handleRevisionAction(w, r, func(revisionID int64) (any, error) { return s.KiCadExport(id, revisionID) })
	case "kicad-verify":
		handleRevisionAction(w, r, func(revisionID int64) (any, error) { return s.KiCadVerify(id, revisionID) })
	case "schematic", "schematic-generate", "schematic-render", "kicad-schematic-import":
		a.handleDesignSchematic(w, r, app, s, id, action)
	case "production-readiness":
		handleRevisionAction(w, r, func(revisionID int64) (any, error) {
			report, artifact, err := s.ProductionReadiness(id, revisionID)
			return map[string]any{"result": report, "artifact": artifact}, err
		})
	case "release":
		if r.Method != http.MethodPost {
			writeMethodNotAllowed(w, http.MethodPost)
			return
		}
		var body struct {
			RevisionID int64  `json:"revision_id"`
			Note       string `json:"note"`
		}
		if err := decodeBody(r, &body); err != nil {
			writeHTTPError(w, err)
			return
		}
		artifact, err := s.Release(r.Context(), id, body.RevisionID, body.Note)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		writeJSON(w, 201, map[string]any{"artifact": artifact})
	case "copy", "template-apply", "lcsc-match":
		a.handleDesignV011(w, r, app, id, action)
	case "rename":
		a.handleDesignRename(w, r, app, id)
	case "library-place":
		a.handleDesignLibraryPlace(w, r, app, id)
	case "release-overview", "bringup", "orders", "assembly", "firmware-header", "fab-profiles", "bom-source", "panelize":
		a.handleDesignV010(w, r, app, id, action)
	case "artifacts":
		if r.Method != http.MethodGet {
			writeMethodNotAllowed(w, http.MethodGet)
			return
		}
		revisionID, err := queryRevisionID(r)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		items, err := s.store.ListArtifacts(s.project, id, revisionID)
		if err != nil {
			writeHTTPError(w, err)
			return
		}
		writeJSON(w, 200, map[string]any{"artifacts": items})
	default:
		writeJSONError(w, 404, "not found")
	}
}

func (a *App) handleKiCadImport(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, http.MethodPost)
		return
	}
	s, err := a.service(a.requestCtx(r))
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	var body struct {
		Name    string `json:"name"`
		Content string `json:"content"`
		Note    string `json:"note"`
	}
	if err = decodeBody(r, &body); err != nil {
		writeHTTPError(w, err)
		return
	}
	if strings.TrimSpace(body.Name) == "" || strings.TrimSpace(body.Content) == "" {
		writeHTTPError(w, errors.New("name and KiCad content are required"))
		return
	}
	design, err := s.KiCadImport(body.Name, []byte(body.Content), body.Note, "ui")
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	writeJSON(w, 201, map[string]any{"design": design})
}

// queryRevisionID reads ?revision_id=. Absent means the current revision; a
// value that is not a revision id is an error, never the current revision.
func queryRevisionID(r *http.Request) (int64, error) {
	text := strings.TrimSpace(r.URL.Query().Get("revision_id"))
	if text == "" {
		return 0, nil
	}
	id, err := strconv.ParseInt(text, 10, 64)
	if err != nil || id < 0 {
		return 0, fmt.Errorf("revision_id %q is not a revision id", text)
	}
	return id, nil
}

// handleRevisionAction runs a POST action whose body is {revision_id?}. A body
// that cannot be read is refused rather than run on the current revision.
func handleRevisionAction(w http.ResponseWriter, r *http.Request, fn func(revisionID int64) (any, error)) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, http.MethodPost)
		return
	}
	var body struct {
		RevisionID int64 `json:"revision_id"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeHTTPError(w, err)
		return
	}
	value, err := fn(body.RevisionID)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	writeJSON(w, 200, value)
}
func (a *App) handleRevision(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, http.MethodGet)
		return
	}
	s, err := a.service(a.requestCtx(r))
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	revisionParts := splitPath(strings.TrimPrefix(r.URL.Path, "/api/revisions/"))
	if len(revisionParts) == 0 {
		writeJSONError(w, 400, "invalid revision id")
		return
	}
	id, err := strconv.ParseInt(revisionParts[0], 10, 64)
	if err != nil || id <= 0 {
		writeJSONError(w, 400, "invalid revision id")
		return
	}
	if len(revisionParts) == 2 {
		a.handleRevisionSchematic(w, r, s, id, revisionParts[1])
		return
	} else if len(revisionParts) > 2 {
		writeJSONError(w, 404, "not found")
		return
	}
	revision, err := s.store.GetRevision(s.project, id)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"revision": revision})
}
func (a *App) handleArtifact(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, http.MethodGet)
		return
	}
	s, err := a.service(a.requestCtx(r))
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	parts := splitPath(strings.TrimPrefix(r.URL.Path, "/api/artifacts/"))
	if len(parts) != 2 || parts[1] != "content" {
		writeJSONError(w, 404, "not found")
		return
	}
	id, err := strconv.ParseInt(parts[0], 10, 64)
	if err != nil || id <= 0 {
		writeJSONError(w, 400, "invalid artifact id")
		return
	}
	artifact, err := s.store.GetArtifact(s.project, id)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	body, err := readArtifactBody(artifact)
	if err != nil {
		if errors.Is(err, os.ErrNotExist) {
			writeJSONError(w, 410, "local artifact is unavailable; use its Storage file id")
		} else {
			writeHTTPError(w, err)
		}
		return
	}
	w.Header().Set("Content-Type", artifact.ContentType)
	w.Header().Set("Content-Disposition", fmt.Sprintf("attachment; filename=%q", filepath.Base(artifact.Name)))
	w.Header().Set("ETag", `"`+artifact.SHA256+`"`)
	http.ServeContent(w, r, artifact.Name, time.Time{}, bytes.NewReader(body))
}
func (a *App) handleExamples(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, http.MethodGet)
		return
	}
	writeJSON(w, 200, pcbExamples())
}
func (a *App) handleWiringLibrary(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, http.MethodGet)
		return
	}
	writeJSON(w, 200, wiringLibraryResponse())
}
func (a *App) handleWiringExample(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, 200, map[string]any{"template": "arduino-led-breadboard", "definition": arduinoLEDExample()})
		return
	}
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, http.MethodGet, http.MethodPost)
		return
	}
	args, err := decodeArgs(r)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	result, err := a.toolWiringExampleCreate(r.Context(), a.requestCtx(r), args)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	writeJSON(w, 201, result)
}
func (a *App) handleMechanicalExample(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, 200, map[string]any{"template": "raspberry-pi-4-mechanical", "definition": raspberryPi4MechanicalExample()})
		return
	}
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, http.MethodGet, http.MethodPost)
		return
	}
	args, err := decodeArgs(r)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	result, err := a.toolMechanicalExampleCreate(r.Context(), a.requestCtx(r), args)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	writeJSON(w, 201, result)
}
func (a *App) handleDHT22Example(w http.ResponseWriter, r *http.Request) {
	if r.Method == http.MethodGet {
		writeJSON(w, 200, map[string]any{"template": "dht22-sensor-node", "definition": dht22SensorNodeExample()})
		return
	}
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, http.MethodGet, http.MethodPost)
		return
	}
	args, err := decodeArgs(r)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	result, err := a.toolDHT22ExampleCreate(r.Context(), a.requestCtx(r), args)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	writeJSON(w, 201, result)
}
func (a *App) handleProviders(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		writeMethodNotAllowed(w, http.MethodGet)
		return
	}
	result, err := a.toolProvidersStatus(r.Context(), a.requestCtx(r), nil)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	writeJSON(w, 200, result)
}

func splitPath(path string) []string {
	parts := strings.Split(strings.Trim(path, "/"), "/")
	if len(parts) == 1 && parts[0] == "" {
		return nil
	}
	return parts
}
func decodeBody(r *http.Request, out any) error {
	if r.Body == nil {
		return nil
	}
	dec := json.NewDecoder(io.LimitReader(r.Body, 8<<20))
	dec.UseNumber()
	if err := dec.Decode(out); err != nil {
		if errors.Is(err, io.EOF) {
			return nil
		}
		return fmt.Errorf("invalid JSON: %w", err)
	}
	return nil
}

// decodeArgs reads a JSON object of tool arguments. The map is never nil, also
// for an empty body or a literal null.
func decodeArgs(r *http.Request) (map[string]any, error) {
	args := map[string]any{}
	if err := decodeBody(r, &args); err != nil {
		return nil, err
	}
	if args == nil {
		args = map[string]any{}
	}
	return args, checkIntegerArgs(args, "revision_id", "expected_parent_id", "template_revision_id", "source_revision_id")
}
func writeJSON(w http.ResponseWriter, status int, value any) {
	w.Header().Set("Content-Type", "application/json")
	w.Header().Set("Cache-Control", "no-store")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(value)
}
func writeJSONError(w http.ResponseWriter, status int, message string) {
	writeJSON(w, status, map[string]string{"error": message})
}
func writeHTTPError(w http.ResponseWriter, err error) {
	switch {
	case errors.Is(err, errNotFound):
		writeJSONError(w, 404, err.Error())
	case errors.Is(err, errRevisionConflict):
		writeJSONError(w, 409, err.Error())
	default:
		writeJSONError(w, 400, err.Error())
	}
}
func writeMethodNotAllowed(w http.ResponseWriter, methods ...string) {
	w.Header().Set("Allow", strings.Join(methods, ", "))
	writeJSONError(w, 405, "method not allowed")
}
