package browserbase

import (
	"testing"

	computer "github.com/apteva/apps/mcp/computer/internal/browser/api"
	"github.com/apteva/apps/mcp/computer/internal/browser/providertest"
)

func failingProvider(t *testing.T, mode providertest.Mode) *Computer {
	t.Helper()
	server := providertest.Server(t, mode, func(wsBase string) string {
		return `{"id":"s1","status":"RUNNING","connectUrl":"` + wsBase + `/cdp?apiKey=` + providertest.APIKey + `&signingKey=` + providertest.ConnectToken + `"}`
	})
	previous := apiBase
	apiBase = server.URL
	t.Cleanup(func() { apiBase = previous })
	c, err := New(providertest.APIKey, "project", computer.DisplaySize{Width: 800, Height: 600})
	if err != nil {
		t.Fatal(err)
	}
	return c
}

func TestOpenErrorsNeverContainCredentials(t *testing.T) {
	for name, mode := range map[string]providertest.Mode{"dial": providertest.RefuseDial, "create": providertest.RefuseCreate} {
		t.Run(name, func(t *testing.T) {
			options := computer.OpenOptions{URL: "https://example.com/"}
			options.ExternalProxy = &computer.ExternalProxy{Server: "http://proxy.test:8080", Username: "user", Password: providertest.ProxyPassword}
			providertest.CheckErrorsAreSafe(t, failingProvider(t, mode), options)
		})
	}
}

func TestOpenStopsWhenTheCallerDoes(t *testing.T) {
	providertest.CheckOpenHonorsDeadline(t, failingProvider(t, providertest.SilentCDP))
}
