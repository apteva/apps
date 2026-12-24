// Package dialogs answers native alert, confirm, prompt and beforeunload
// dialogs. An unanswered dialog blocks every later command on its page.
//
// alert and beforeunload are accepted. confirm and prompt are dismissed,
// because accepting one can commit something the caller never saw; a caller
// opts in to accepting the next one with Action.Dialog.
package dialogs

import (
	"context"
	"fmt"
	"os"
	"sync"
	"time"

	computer "github.com/apteva/apps/mcp/computer/internal/browser/api"
	"github.com/apteva/apps/mcp/computer/internal/browser/cdptabs"
	"github.com/chromedp/cdproto/page"
	"github.com/chromedp/chromedp"
)

const (
	maxRecords = 50
	maxMessage = 1000
	// armedFor covers a dialog the page opens after a request, without leaving
	// the answer waiting for an unrelated dialog much later.
	armedFor = 30 * time.Second
)

// Handler is embedded by each CDP backend. The zero value is ready to use.
type Handler struct {
	mu       sync.Mutex
	attached map[context.Context]bool
	records  []*computer.Dialog
	answer   string
	text     string
	until    time.Time
}

// AttachDialogs answers dialogs on the tab bound to ctx. Call it for every tab
// the session follows; repeated calls for one tab are ignored.
func (h *Handler) AttachDialogs(ctx context.Context) {
	if ctx == nil || chromedp.FromContext(ctx) == nil {
		return
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	for old := range h.attached {
		if old.Err() != nil {
			delete(h.attached, old)
		}
	}
	if h.attached[ctx] {
		return
	}
	if h.attached == nil {
		h.attached = make(map[context.Context]bool)
	}
	h.attached[ctx] = true
	chromedp.ListenTarget(ctx, func(event any) {
		opening, ok := event.(*page.EventJavascriptDialogOpening)
		if !ok {
			return
		}
		record, accept := h.decide(opening, cdptabs.ActiveID(ctx))
		// Listener callbacks block the event loop that delivers the reply.
		go func() {
			reply := page.HandleJavaScriptDialog(accept)
			if accept && opening.Type == page.DialogTypePrompt {
				reply = reply.WithPromptText(record.Text)
			}
			// Not bound to the caller's request: a cancelled call must not
			// leave the page frozen.
			bounded, cancel := context.WithTimeout(ctx, 10*time.Second)
			defer cancel()
			if err := chromedp.Run(bounded, reply); err != nil && ctx.Err() == nil {
				fmt.Fprintf(os.Stderr, "[BROWSER] %s dialog could not be answered: %v\n", record.Type, err)
				h.mu.Lock()
				record.Error = err.Error()
				h.mu.Unlock()
			}
		}()
	})
}

// ArmDialog applies an action's dialog choice. Waiting and looking keep an
// earlier choice, since a page may ask only after a request completes; any
// other action drops it.
func (h *Handler) ArmDialog(action computer.Action) {
	h.mu.Lock()
	defer h.mu.Unlock()
	if action.Dialog == "" {
		switch action.Type {
		case "screenshot", "wait", "wait_for", "wait_for_stable":
			return
		}
	}
	h.answer, h.text, h.until = action.Dialog, action.DialogText, time.Now().Add(armedFor)
}

func (h *Handler) decide(event *page.EventJavascriptDialogOpening, tabID string) (*computer.Dialog, bool) {
	h.mu.Lock()
	defer h.mu.Unlock()
	record := &computer.Dialog{Type: string(event.Type), Message: truncate(event.Message), TabID: tabID}
	accept := event.Type == page.DialogTypeAlert || event.Type == page.DialogTypeBeforeunload
	if event.Type != page.DialogTypeAlert && h.answer != "" {
		if time.Now().Before(h.until) {
			accept, record.Requested = h.answer == "accept", true
		}
		if accept && event.Type == page.DialogTypePrompt {
			record.Text = h.text
			if record.Text == "" {
				record.Text = event.DefaultPrompt
			}
		}
		h.answer, h.text = "", ""
	}
	record.Answer = "dismissed"
	if accept {
		record.Answer = "accepted"
	}
	h.records = append(h.records, record)
	if len(h.records) > maxRecords {
		h.records = h.records[len(h.records)-maxRecords:]
	}
	fmt.Fprintf(os.Stderr, "[BROWSER] %s dialog %s\n", record.Type, record.Answer)
	return record, accept
}

// TakeDialogs implements computer.DialogReporter.
func (h *Handler) TakeDialogs() []computer.Dialog {
	h.mu.Lock()
	defer h.mu.Unlock()
	if len(h.records) == 0 {
		return nil
	}
	out := make([]computer.Dialog, 0, len(h.records))
	for _, record := range h.records {
		out = append(out, *record)
	}
	h.records = nil
	return out
}

func truncate(value string) string {
	if runes := []rune(value); len(runes) > maxMessage {
		return string(runes[:maxMessage]) + "..."
	}
	return value
}
