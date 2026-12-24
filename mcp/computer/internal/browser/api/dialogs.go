package api

// Dialog is one native JavaScript dialog the browser answered. An open dialog
// freezes its page, so it is always answered at once and reported afterwards.
type Dialog struct {
	Type    string `json:"type"` // alert, confirm, prompt, beforeunload
	Message string `json:"message"`
	Answer  string `json:"answer"` // accepted or dismissed
	Text    string `json:"text,omitempty"`
	// Requested is true when the caller chose the answer for this dialog.
	Requested bool   `json:"requested,omitempty"`
	TabID     string `json:"tab_id,omitempty"`
	Error     string `json:"error,omitempty"`
}

// DialogReporter returns the dialogs answered since the previous call.
type DialogReporter interface{ TakeDialogs() []Dialog }
