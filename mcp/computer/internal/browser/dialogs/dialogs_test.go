package dialogs

import (
	"testing"
	"time"

	computer "github.com/apteva/apps/mcp/computer/internal/browser/api"
	"github.com/chromedp/cdproto/page"
)

func ask(h *Handler, kind page.DialogType) computer.Dialog {
	record, accept := h.decide(&page.EventJavascriptDialogOpening{Type: kind, Message: "m", DefaultPrompt: "default"}, "tab")
	if accept != (record.Answer == "accepted") {
		panic("the reported answer differs from the one sent")
	}
	return *record
}

func TestDefaultAnswersNeverConfirm(t *testing.T) {
	h := &Handler{}
	for kind, want := range map[page.DialogType]string{
		page.DialogTypeAlert: "accepted", page.DialogTypeBeforeunload: "accepted",
		page.DialogTypeConfirm: "dismissed", page.DialogTypePrompt: "dismissed",
	} {
		if got := ask(h, kind); got.Answer != want || got.Requested || got.Text != "" {
			t.Errorf("%s: %+v", kind, got)
		}
	}
	if got := h.TakeDialogs(); len(got) != 4 {
		t.Fatalf("reported %d dialogs", len(got))
	}
	if got := h.TakeDialogs(); got != nil {
		t.Fatalf("reported twice: %+v", got)
	}
}

func TestOptInAcceptsOnlyTheNextQuestion(t *testing.T) {
	h := &Handler{}
	h.ArmDialog(computer.Action{Type: "click", Dialog: "accept", DialogText: "typed"})
	h.ArmDialog(computer.Action{Type: "wait_for"})
	if got := ask(h, page.DialogTypeAlert); got.Requested {
		t.Fatalf("an alert used the choice up: %+v", got)
	}
	if got := ask(h, page.DialogTypePrompt); got.Answer != "accepted" || got.Text != "typed" || !got.Requested {
		t.Fatalf("prompt: %+v", got)
	}
	if got := ask(h, page.DialogTypeConfirm); got.Answer != "dismissed" {
		t.Fatalf("second question was accepted: %+v", got)
	}

	h.ArmDialog(computer.Action{Type: "click", Dialog: "accept"})
	if got := ask(h, page.DialogTypePrompt); got.Text != "default" {
		t.Fatalf("empty prompt text must keep the page default: %+v", got)
	}
	h.ArmDialog(computer.Action{Type: "click", Dialog: "accept"})
	h.ArmDialog(computer.Action{Type: "click"})
	if got := ask(h, page.DialogTypeConfirm); got.Answer != "dismissed" {
		t.Fatalf("a later click inherited the choice: %+v", got)
	}
	h.ArmDialog(computer.Action{Type: "click", Dialog: "accept"})
	h.until = time.Now().Add(-time.Second)
	if got := ask(h, page.DialogTypeConfirm); got.Answer != "dismissed" {
		t.Fatalf("an expired choice was used: %+v", got)
	}
	h.ArmDialog(computer.Action{Type: "click", Dialog: "dismiss"})
	if got := ask(h, page.DialogTypeBeforeunload); got.Answer != "dismissed" || !got.Requested {
		t.Fatalf("explicit dismiss: %+v", got)
	}
}
