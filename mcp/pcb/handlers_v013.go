package main

import (
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// handleDefinitionApply serves POST /api/definitions/apply: it runs typed
// operations on a definition the editor has not saved yet and returns the
// result. Nothing is stored. The panel uses it so that placing a part or
// flipping it to the back follows the same rules as pcb_operations_apply.
func (a *App) handleDefinitionApply(w http.ResponseWriter, r *http.Request) {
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
		Definition json.RawMessage `json:"definition"`
		Operations []Operation     `json:"operations"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeHTTPError(w, err)
		return
	}
	if len(body.Definition) == 0 {
		writeHTTPError(w, errors.New("definition is required"))
		return
	}
	base, err := decodeDefinition(body.Definition)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	for i := range body.Operations {
		op := &body.Operations[i]
		if op.Type != "component.add_from_library" || op.LibraryPart != nil || op.LibraryPartID == "" {
			continue
		}
		if op.LibraryPart, err = s.store.GetLibraryPart(s.project, op.LibraryPartID); err != nil {
			writeLibraryError(w, err)
			return
		}
	}
	raw, _, _, err := applyOperations(base, body.Operations)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"definition": json.RawMessage(raw)})
}

// handleDesignRename serves POST /api/designs/{id}/rename {name}.
func (a *App) handleDesignRename(w http.ResponseWriter, r *http.Request, app *sdk.AppCtx, id int64) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, http.MethodPost)
		return
	}
	s, err := a.service(app)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	var body struct {
		Name string `json:"name"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeHTTPError(w, err)
		return
	}
	design, err := s.store.RenameDesign(s.project, id, body.Name)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	writeJSON(w, 200, map[string]any{"design": design})
}

// RenameDesign changes the name shown in lists. Revisions are immutable and
// keep the name they were saved with.
func (s *Store) RenameDesign(project string, id int64, name string) (*Design, error) {
	name = strings.TrimSpace(name)
	if name == "" || len(name) > 160 {
		return nil, errors.New("name must be 1 to 160 characters")
	}
	res, err := s.db.Exec(`UPDATE pcb_designs SET name=?,updated_at=CURRENT_TIMESTAMP WHERE project_id=? AND id=?`, name, project, id)
	if err != nil {
		return nil, err
	}
	if n, _ := res.RowsAffected(); n == 0 {
		return nil, errNotFound
	}
	return s.GetDesign(project, id)
}

// handleDefinitionPours serves POST /api/definitions/pours: the copper each
// pour of an unsaved definition would make, as SVG path data in board
// millimetres. The editor draws it instead of the bare outline.
func (a *App) handleDefinitionPours(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		writeMethodNotAllowed(w, http.MethodPost)
		return
	}
	var body struct {
		Definition json.RawMessage `json:"definition"`
	}
	if err := decodeBody(r, &body); err != nil {
		writeHTTPError(w, err)
		return
	}
	if len(body.Definition) == 0 {
		writeHTTPError(w, errors.New("definition is required"))
		return
	}
	def, err := decodeDefinition(body.Definition)
	if err != nil {
		writeHTTPError(w, err)
		return
	}
	pours := map[string]string{}
	for _, fill := range zoneFills(def) {
		path := ""
		for _, island := range fill.Islands {
			path += islandPath(island)
		}
		pours[fill.ZoneID] = path
	}
	writeJSON(w, 200, map[string]any{"pours": pours})
}
