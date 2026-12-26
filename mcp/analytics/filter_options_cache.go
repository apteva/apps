package main

import (
	"context"
	"encoding/json"
	"net/http"
	"sync"
	"time"
)

// Listing the values of a property reads every event of a topic, which takes
// seconds on a busy site, while the list itself hardly changes. Lists that
// were slow to build are kept and refreshed behind the reader's back; quick
// ones are always read fresh.
const (
	filterOptionsSlow  = 300 * time.Millisecond
	filterOptionsFresh = time.Minute
	filterOptionsKeep  = 30 * time.Minute
	filterOptionsMax   = 256
)

type filterOptionsEntry struct {
	options    []map[string]any
	at         time.Time
	refreshing bool
}

var filterOptions = struct {
	sync.Mutex
	entries map[string]*filterOptionsEntry
}{entries: map[string]*filterOptionsEntry{}}

func cachedFilterOptions(r *http.Request, project string, filter map[string]any) ([]map[string]any, error) {
	raw, _ := json.Marshal([]any{project, filter})
	key := string(raw)
	filterOptions.Lock()
	entry := filterOptions.entries[key]
	if entry != nil && time.Since(entry.at) < filterOptionsKeep {
		options := entry.options
		if time.Since(entry.at) > filterOptionsFresh && !entry.refreshing {
			entry.refreshing = true
			go refreshFilterOptions(key, project, filter)
		}
		filterOptions.Unlock()
		return options, nil
	}
	filterOptions.Unlock()
	return buildFilterOptions(requestReadDB(r), key, project, filter)
}

func refreshFilterOptions(key, project string, filter map[string]any) {
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if _, err := buildFilterOptions(contextualDB{db: readPool(globalCtx), ctx: ctx}, key, project, filter); err != nil {
		filterOptions.Lock()
		delete(filterOptions.entries, key)
		filterOptions.Unlock()
	}
}

func buildFilterOptions(db sqlRunner, key, project string, filter map[string]any) ([]map[string]any, error) {
	start := time.Now()
	options, err := dashboardFilterOptions(db, project, filter)
	if err != nil {
		return nil, err
	}
	filterOptions.Lock()
	defer filterOptions.Unlock()
	if time.Since(start) < filterOptionsSlow {
		delete(filterOptions.entries, key)
		return options, nil
	}
	if len(filterOptions.entries) >= filterOptionsMax {
		for old, entry := range filterOptions.entries {
			if time.Since(entry.at) > filterOptionsFresh {
				delete(filterOptions.entries, old)
			}
		}
	}
	if len(filterOptions.entries) < filterOptionsMax || filterOptions.entries[key] != nil {
		filterOptions.entries[key] = &filterOptionsEntry{options: options, at: time.Now()}
	}
	return options, nil
}
