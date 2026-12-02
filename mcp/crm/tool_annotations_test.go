package main

import (
	"reflect"
	"testing"
)

// Tools allowed to declare themselves read-only. imports_list and
// import_status come from the SDK's imports and only read run records.
var explicitlyReadOnly = map[string]bool{
	"contacts_attribute_definitions_list": true, "conversation_drafts_get": true, "conversation_drafts_list": true,
	"imports_list": true, "import_status": true,
}

func TestInboxToolIsExplicitlyReadOnly(t *testing.T) {
	found := false
	for _, tool := range (&App{}).MCPTools() {
		if tool.Name == "conversations_inbox" {
			found = true
			want := map[string]any{"readOnlyHint": true, "destructiveHint": false}
			if !reflect.DeepEqual(tool.Annotations, want) {
				t.Fatalf("inbox annotations=%#v, want %#v", tool.Annotations, want)
			}
		} else if !explicitlyReadOnly[tool.Name] && tool.Annotations["readOnlyHint"] == true {
			t.Errorf("unexpected blanket read-only annotation on %q", tool.Name)
		}
	}
	if !found {
		t.Fatal("conversations_inbox not registered")
	}
}
