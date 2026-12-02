package main

import (
	"context"
	"database/sql"
	"fmt"
	"strconv"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

// Importing from Notion: every page the connection can see becomes a note.
//
//   - The page's blocks become the note's text (headings, lists, to-dos,
//     quotes, code, tables). A block Notes has no form for (an image, a
//     file, an embed) leaves a line saying so.
//   - The folder is the page's parent: the parent page's title, the
//     database's title for a database row, or "Notion" at the top level.
//   - A database row keeps its properties as "Name: value" lines above the
//     text. Values of a multi-select called Tags become the note's tags.
//   - The note's metadata keeps the page's id, link and last edit time.
//
// A page is read again only when Notion says it was edited since the last
// import. Pages in Notion's trash are skipped. Nothing is written to Notion.
//
// When a page changed in Notion, its note's title, text, folder and tags
// are replaced by the page's: edits made to an imported note in Notes are
// kept only until its page changes.

const (
	notionSource = "notion"
	notionRole   = "notion_source"

	notionRootFolder = "Notion"
	// A page deeper than this many nested block levels keeps a line saying
	// more was left out.
	notionMaxDepth = 4
	// The most blocks read for one page.
	notionMaxBlocks = 2000
)

type notionRichText struct {
	PlainText string `json:"plain_text"`
	Href      string `json:"href"`
}

type notionParent struct {
	Type       string `json:"type"`
	PageID     string `json:"page_id"`
	DatabaseID string `json:"database_id"`
}

type notionProperty struct {
	Type        string           `json:"type"`
	Title       []notionRichText `json:"title"`
	RichText    []notionRichText `json:"rich_text"`
	Number      *float64         `json:"number"`
	Checkbox    *bool            `json:"checkbox"`
	URL         *string          `json:"url"`
	Email       *string          `json:"email"`
	PhoneNumber *string          `json:"phone_number"`
	Select      *struct {
		Name string `json:"name"`
	} `json:"select"`
	Status *struct {
		Name string `json:"name"`
	} `json:"status"`
	MultiSelect []struct {
		Name string `json:"name"`
	} `json:"multi_select"`
	Date *struct {
		Start string `json:"start"`
		End   string `json:"end"`
	} `json:"date"`
	People []struct {
		Name string `json:"name"`
	} `json:"people"`
}

type notionPage struct {
	ID             string                    `json:"id"`
	URL            string                    `json:"url"`
	LastEditedTime string                    `json:"last_edited_time"`
	Archived       bool                      `json:"archived"`
	InTrash        bool                      `json:"in_trash"`
	Parent         notionParent              `json:"parent"`
	Properties     map[string]notionProperty `json:"properties"`
}

type notionBlockBody struct {
	RichText []notionRichText   `json:"rich_text"`
	Checked  bool               `json:"checked"`
	Language string             `json:"language"`
	Title    string             `json:"title"`
	URL      string             `json:"url"`
	Expr     string             `json:"expression"`
	Cells    [][]notionRichText `json:"cells"`
	Caption  []notionRichText   `json:"caption"`
}

type notionBlock struct {
	ID          string `json:"id"`
	Type        string `json:"type"`
	HasChildren bool   `json:"has_children"`
	// The body sits under a key named after the type; decoded by hand.
	body notionBlockBody
}

func (a *App) importSources() []sdk.ImportSource {
	return []sdk.ImportSource{{Source: notionSource, Role: notionRole, Run: importNotion}}
}

func importNotion(ctx context.Context, run *sdk.ImportRun) error {
	// Every page first: a page's folder is its parent's title, and the
	// parent can come after it in the listing.
	var pages []notionPage
	cursor := ""
	for {
		input := map[string]any{
			"page_size": 100,
			"filter":    map[string]any{"property": "object", "value": "page"},
			"sort":      map[string]any{"direction": "descending", "timestamp": "last_edited_time"},
		}
		if cursor != "" {
			input["start_cursor"] = cursor
		}
		var page struct {
			Results    []notionPage `json:"results"`
			HasMore    bool         `json:"has_more"`
			NextCursor string       `json:"next_cursor"`
		}
		if err := run.Call(ctx, "search", input, &page); err != nil {
			return err
		}
		pages = append(pages, page.Results...)
		if !page.HasMore || page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	run.SetTotal(len(pages))

	titles := make(map[string]string, len(pages))
	for _, p := range pages {
		titles[p.ID] = notionPageTitle(p)
	}
	databases := map[string]string{}
	folderFor := func(p notionPage) string {
		switch p.Parent.Type {
		case "page_id":
			if title := titles[p.Parent.PageID]; title != "" {
				return title
			}
		case "database_id":
			id := p.Parent.DatabaseID
			title, known := databases[id]
			if !known {
				var db struct {
					Title []notionRichText `json:"title"`
				}
				// A database the connection cannot read still has rows we
				// were given; they go to the top-level folder.
				if err := run.Call(ctx, "get_database", map[string]any{"database_id": id}, &db); err == nil {
					title = strings.TrimSpace(notionPlain(db.Title))
				}
				databases[id] = title
			}
			if title != "" {
				return title
			}
		}
		return notionRootFolder
	}

	db := run.App().AppDB()
	for _, p := range pages {
		if err := ctx.Err(); err != nil {
			return err
		}
		title := titles[p.ID]
		if p.Archived || p.InTrash {
			run.Skipped(p.ID, title, "in Notion's trash")
			continue
		}
		run.Progress(title)
		hash := sdk.ImportHash(p.LastEditedTime)
		item, err := run.Lookup(p.ID, hash)
		if err != nil {
			return err
		}
		if !item.Changed {
			run.Unchanged()
			continue
		}
		if run.Preview() {
			run.WouldWrite(item.LocalID != "")
			continue
		}
		text, err := notionPageText(ctx, run, p)
		if err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			run.Failed(p.ID, title, err)
			continue
		}
		args := map[string]any{
			"title":  title,
			"body":   text,
			"folder": folderFor(p),
			"kind":   "note",
			"source": "import",
			"tags":   notionTags(p),
			"metadata": map[string]any{
				"notion_id":          p.ID,
				"notion_url":         p.URL,
				"notion_last_edited": p.LastEditedTime,
			},
		}
		localID, err := saveImportedNote(db, run.ProjectID(), item.LocalID, args)
		if err != nil {
			run.Failed(p.ID, title, err)
			continue
		}
		if err := run.Record(nil, p.ID, localID, hash); err != nil {
			return err
		}
	}
	return nil
}

// saveImportedNote updates the note an earlier import made, or creates one
// when there is none (first import, or the note was deleted since).
func saveImportedNote(db *sql.DB, projectID, localID string, args map[string]any) (string, error) {
	if id, err := strconv.ParseInt(localID, 10, 64); err == nil && id > 0 {
		existing, err := getNote(db, projectID, id)
		if err != nil {
			return "", err
		}
		if existing != nil {
			args["id"] = id
			note, err := updateNoteFromArgs(db, projectID, args)
			if err != nil {
				return "", err
			}
			return strconv.FormatInt(note.ID, 10), nil
		}
	}
	note, err := createNoteFromArgs(db, projectID, args)
	if err != nil {
		return "", err
	}
	return strconv.FormatInt(note.ID, 10), nil
}

func notionPlain(parts []notionRichText) string {
	var b strings.Builder
	for _, part := range parts {
		b.WriteString(part.PlainText)
	}
	return b.String()
}

func notionPageTitle(p notionPage) string {
	for _, property := range p.Properties {
		if property.Type == "title" {
			if title := strings.TrimSpace(notionPlain(property.Title)); title != "" {
				return title
			}
		}
	}
	return "Untitled"
}

// notionTags returns "notion" plus the values of a multi-select called Tags.
func notionTags(p notionPage) []string {
	tags := []string{"notion"}
	for name, property := range p.Properties {
		if property.Type == "multi_select" && strings.EqualFold(strings.TrimSpace(name), "tags") {
			for _, option := range property.MultiSelect {
				if tag := strings.TrimSpace(option.Name); tag != "" {
					tags = append(tags, tag)
				}
			}
		}
	}
	return tags
}

// notionPropertyLines renders a database row's properties, in name order,
// leaving out the title and anything empty.
func notionPropertyLines(p notionPage) []string {
	names := make([]string, 0, len(p.Properties))
	for name := range p.Properties {
		names = append(names, name)
	}
	sortStrings(names)
	var lines []string
	for _, name := range names {
		property := p.Properties[name]
		value := ""
		switch property.Type {
		case "rich_text":
			value = notionPlain(property.RichText)
		case "number":
			if property.Number != nil {
				value = strconv.FormatFloat(*property.Number, 'f', -1, 64)
			}
		case "checkbox":
			if property.Checkbox != nil {
				value = map[bool]string{true: "Yes", false: "No"}[*property.Checkbox]
			}
		case "url":
			value = derefString(property.URL)
		case "email":
			value = derefString(property.Email)
		case "phone_number":
			value = derefString(property.PhoneNumber)
		case "select":
			if property.Select != nil {
				value = property.Select.Name
			}
		case "status":
			if property.Status != nil {
				value = property.Status.Name
			}
		case "multi_select":
			var options []string
			for _, option := range property.MultiSelect {
				options = append(options, option.Name)
			}
			value = strings.Join(options, ", ")
		case "date":
			if property.Date != nil {
				value = property.Date.Start
				if property.Date.End != "" {
					value += " → " + property.Date.End
				}
			}
		case "people":
			var people []string
			for _, person := range property.People {
				if person.Name != "" {
					people = append(people, person.Name)
				}
			}
			value = strings.Join(people, ", ")
		}
		if value = strings.TrimSpace(value); value != "" {
			lines = append(lines, name+": "+value)
		}
	}
	return lines
}

func derefString(s *string) string {
	if s == nil {
		return ""
	}
	return *s
}

func sortStrings(values []string) {
	for i := 1; i < len(values); i++ {
		for j := i; j > 0 && values[j] < values[j-1]; j-- {
			values[j], values[j-1] = values[j-1], values[j]
		}
	}
}

// notionPageText reads a page's blocks and returns them as text.
func notionPageText(ctx context.Context, run *sdk.ImportRun, p notionPage) (string, error) {
	var lines []string
	if p.Parent.Type == "database_id" {
		if properties := notionPropertyLines(p); len(properties) > 0 {
			lines = append(lines, properties...)
			lines = append(lines, "")
		}
	}
	budget := notionMaxBlocks
	body, err := notionBlocksText(ctx, run, p.ID, 0, &budget)
	if err != nil {
		return "", err
	}
	lines = append(lines, body...)
	if budget <= 0 {
		lines = append(lines, "", fmt.Sprintf("[The rest of this page was not imported: it has more than %d blocks.]", notionMaxBlocks))
	}
	return strings.Trim(strings.Join(lines, "\n"), "\n "), nil
}

func notionBlocksText(ctx context.Context, run *sdk.ImportRun, blockID string, depth int, budget *int) ([]string, error) {
	indent := strings.Repeat("  ", depth)
	var lines []string
	cursor, number := "", 0
	for *budget > 0 {
		input := map[string]any{"block_id": blockID, "page_size": 100}
		if cursor != "" {
			input["start_cursor"] = cursor
		}
		var page struct {
			Results    []map[string]any `json:"results"`
			HasMore    bool             `json:"has_more"`
			NextCursor string           `json:"next_cursor"`
		}
		if err := run.Call(ctx, "list_blocks", input, &page); err != nil {
			return nil, err
		}
		for _, raw := range page.Results {
			if *budget <= 0 {
				break
			}
			*budget--
			block := decodeNotionBlock(raw)
			if block.Type != "numbered_list_item" {
				number = 0
			}
			text := notionPlain(block.body.RichText)
			children := block.HasChildren
			switch block.Type {
			case "paragraph":
				lines = append(lines, indent+text)
			case "heading_1":
				lines = append(lines, "", indent+"# "+text)
			case "heading_2":
				lines = append(lines, "", indent+"## "+text)
			case "heading_3":
				lines = append(lines, "", indent+"### "+text)
			case "bulleted_list_item", "toggle":
				lines = append(lines, indent+"- "+text)
			case "numbered_list_item":
				number++
				lines = append(lines, fmt.Sprintf("%s%d. %s", indent, number, text))
			case "to_do":
				box := "[ ]"
				if block.body.Checked {
					box = "[x]"
				}
				lines = append(lines, indent+"- "+box+" "+text)
			case "quote", "callout":
				lines = append(lines, indent+"> "+text)
			case "code":
				lines = append(lines, indent+"```"+block.body.Language)
				for _, line := range strings.Split(text, "\n") {
					lines = append(lines, indent+line)
				}
				lines = append(lines, indent+"```")
			case "divider":
				lines = append(lines, indent+"---")
			case "equation":
				lines = append(lines, indent+block.body.Expr)
			case "bookmark", "link_preview", "embed":
				if block.body.URL != "" {
					lines = append(lines, indent+block.body.URL)
				}
			case "table_row":
				cells := make([]string, 0, len(block.body.Cells))
				for _, cell := range block.body.Cells {
					cells = append(cells, strings.TrimSpace(notionPlain(cell)))
				}
				lines = append(lines, indent+"| "+strings.Join(cells, " | ")+" |")
			case "child_page":
				// The sub-page is a page of its own and becomes its own note.
				lines = append(lines, indent+"[Sub-page: "+block.body.Title+"]")
				children = false
			case "child_database":
				lines = append(lines, indent+"[Database: "+block.body.Title+"]")
				children = false
			case "table", "column_list", "column", "synced_block":
				// Containers: their content is in their children.
			case "image", "video", "file", "pdf", "audio":
				note := "[" + strings.ToUpper(block.Type[:1]) + block.Type[1:] + " not imported"
				if caption := strings.TrimSpace(notionPlain(block.body.Caption)); caption != "" {
					note += ": " + caption
				}
				lines = append(lines, indent+note+"]")
			default:
				lines = append(lines, indent+"["+strings.ReplaceAll(block.Type, "_", " ")+" not imported]")
				children = false
			}
			if children {
				if depth+1 >= notionMaxDepth {
					lines = append(lines, indent+"  [Deeper content not imported]")
					continue
				}
				// A table's rows and a column's blocks sit at the same level
				// as their container; everything else is indented under it.
				childDepth := depth + 1
				switch block.Type {
				case "table", "column_list", "column", "synced_block":
					childDepth = depth
				}
				nested, err := notionBlocksText(ctx, run, block.ID, childDepth, budget)
				if err != nil {
					return nil, err
				}
				lines = append(lines, nested...)
			}
		}
		if !page.HasMore || page.NextCursor == "" {
			break
		}
		cursor = page.NextCursor
	}
	return lines, nil
}

// decodeNotionBlock reads a block whose body sits under a key named after
// its type ({"type":"paragraph","paragraph":{...}}).
func decodeNotionBlock(raw map[string]any) notionBlock {
	block := notionBlock{}
	block.ID, _ = raw["id"].(string)
	block.Type, _ = raw["type"].(string)
	block.HasChildren, _ = raw["has_children"].(bool)
	body, _ := raw[block.Type].(map[string]any)
	if body == nil {
		return block
	}
	rich := func(value any) []notionRichText {
		items, _ := value.([]any)
		out := make([]notionRichText, 0, len(items))
		for _, item := range items {
			if m, ok := item.(map[string]any); ok {
				text, _ := m["plain_text"].(string)
				out = append(out, notionRichText{PlainText: text})
			}
		}
		return out
	}
	block.body.RichText = rich(body["rich_text"])
	block.body.Caption = rich(body["caption"])
	block.body.Checked, _ = body["checked"].(bool)
	block.body.Language, _ = body["language"].(string)
	block.body.Title, _ = body["title"].(string)
	block.body.URL, _ = body["url"].(string)
	block.body.Expr, _ = body["expression"].(string)
	if cells, ok := body["cells"].([]any); ok {
		for _, cell := range cells {
			block.body.Cells = append(block.body.Cells, rich(cell))
		}
	}
	return block
}
