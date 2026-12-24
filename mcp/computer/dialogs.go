package main

import (
	"errors"
	"fmt"

	backends "github.com/apteva/apps/mcp/computer/internal/browser/api"
)

func validateDialogArgs(action string, args map[string]any) error {
	answer, text := stringArg(args, "dialog"), stringArg(args, "dialog_text")
	if answer == "" && text == "" {
		return nil
	}
	if action != "click" && action != "double_click" && action != "key" {
		return errors.New("dialog and dialog_text are only valid for click, double_click or key")
	}
	if answer != "accept" && answer != "dismiss" {
		return fmt.Errorf("dialog must be accept or dismiss, got %q", answer)
	}
	if text != "" && answer != "accept" {
		return errors.New("dialog_text requires dialog=accept")
	}
	return nil
}

// mergeDialogs reports native dialogs the browser answered since the last
// result, including ones a page opened between two calls.
func mergeDialogs(out map[string]any, comp backends.Computer) {
	reporter, ok := comp.(backends.DialogReporter)
	if !ok {
		return
	}
	answered := reporter.TakeDialogs()
	if len(answered) == 0 {
		return
	}
	out["dialogs"] = answered
	for _, dialog := range answered {
		if dialog.Answer == "dismissed" && !dialog.Requested {
			out["dialog_next_step"] = fmt.Sprintf("The page asked %q and it was dismissed, so the action behind it did not go ahead. If the task authorizes it, repeat the action with dialog=accept.", dialog.Message)
		}
	}
}
