package browserengine

import (
	"net/http/httptest"
	"testing"

	computer "github.com/apteva/apps/mcp/computer/internal/browser/api"
	"github.com/apteva/apps/mcp/computer/internal/browser/providertest"
)

func failingProvider(t *testing.T, mode providertest.Mode) *Computer {
	t.Helper()
	var server *httptest.Server
	server = providertest.Server(t, mode, func(wsBase string) string {
		return `{"data":{"id":"s1","status":"RUNNING","connect_url":"` + wsBase + `/cdp?token=` + providertest.ConnectToken + `","cdp_json_url":"` + server.URL + `/version?token=` + providertest.ConnectToken + `","connect_token":"` + providertest.ConnectToken + `"}}`
	})
	c, err := NewWithOptions(providertest.APIKey, computer.DisplaySize{Width: 800, Height: 600}, Options{BaseURL: server.URL})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestOpenErrorsNeverContainCredentials(t *testing.T) {
	for name, mode := range map[string]providertest.Mode{"dial": providertest.RefuseDial, "create": providertest.RefuseCreate} {
		t.Run(name, func(t *testing.T) {
			options := computer.OpenOptions{URL: "https://example.com/"}

			providertest.CheckErrorsAreSafe(t, failingProvider(t, mode), options)
		})
	}
}

func TestOpenStopsWhenTheCallerDoes(t *testing.T) {
	providertest.CheckOpenHonorsDeadline(t, failingProvider(t, providertest.SilentCDP))
}

// The probe that lists existing pages used to end the connection it had just
// made, so attaching to a running session always failed.
func TestAttachKeepsTheConnectionOfItsProbe(t *testing.T) {
	c := failingProvider(t, providertest.AnswerCDP)
	if err := c.OpenSession(computer.OpenOptions{SessionID: "s1"}); err != nil {
		t.Fatal(err)
	}
	if got := c.ActiveTabID(); got != "page" {
		t.Fatalf("attached to %q, want the existing page", got)
	}
	_ = c.Close()
}
