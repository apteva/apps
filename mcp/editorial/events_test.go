package main

import (
	"reflect"
	"testing"

	tk "github.com/apteva/app-sdk/testkit"
)

// Process triggers filter on what a post is. Every content and release event
// carries brand, format, status and tags, and the manifest documents exactly
// the fields each topic sends.
func TestChangeEventsCarryFilterableFields(t *testing.T) {
	rec := tk.NewEmitRecorder()
	t.Setenv("APTEVA_PROJECT_ID", "")
	ctx := tk.NewAppCtx(t, "apteva.yaml", tk.WithEmitter(rec)).WithProject("alpha")
	a := &App{}
	if e := a.OnMount(ctx); e != nil {
		t.Fatal(e)
	}
	settingsFor(t, a, ctx, map[string]any{
		"brands": []any{map[string]any{"id": "mcm", "name": "My Cloud Mac"}}})

	i := create(t, a, ctx, map[string]any{"title": "M6 launch", "brand_id": "mcm",
		"format": "social_post", "tags": []string{"launch"}, "owner": "Growth"})
	if _, e := a.dispatch(ctx, "releases_create", map[string]any{"item_id": i.ID, "channel": "Website"}); e != nil {
		t.Fatal(e)
	}

	item := rec.EventsByTopic("content.created")
	release := rec.EventsByTopic("release.created")
	if len(item) != 1 || len(release) != 1 {
		t.Fatalf("events: %d content.created, %d release.created", len(item), len(release))
	}
	got := item[0].Data.(map[string]any)
	if got["brand_id"] != "mcm" || got["brand"] != "My Cloud Mac" || got["format"] != "social_post" ||
		got["owner"] != "Growth" || !reflect.DeepEqual(got["tags"], []string{"launch"}) {
		t.Fatalf("item payload %v", got)
	}
	rel := release[0].Data.(map[string]any)
	if rel["brand_id"] != "mcm" || rel["format"] != "social_post" || rel["channel"] != "Website" ||
		rel["title"] != "M6 launch" || !reflect.DeepEqual(rel["tags"], []string{"launch"}) || rel["tags_text"] != ",launch," {
		t.Fatalf("release payload %v", rel)
	}

	docs := map[string]map[string]string{}
	for _, d := range a.Manifest().Provides.Publishes {
		if len(d.Payload) == 0 {
			t.Fatalf("%s has no documented payload", d.Name)
		}
		docs[d.Name] = d.Payload
	}
	for _, ev := range []tk.EmittedEvent{item[0], release[0]} {
		data := ev.Data.(map[string]any)
		for k := range data {
			if _, ok := docs[ev.Topic][k]; !ok {
				t.Fatalf("%s sends %q but the manifest does not document it", ev.Topic, k)
			}
		}
		for k := range docs[ev.Topic] {
			if _, ok := data[k]; !ok {
				t.Fatalf("%s documents %q but does not send it", ev.Topic, k)
			}
		}
	}
}
