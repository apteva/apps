package engine

import (
	"context"
	"fmt"
	"testing"
	"time"
)

func cacheTargets(m *Manager) (total, mapped int64, open int) {
	m.mu.Lock()
	defer m.mu.Unlock()
	for _, d := range m.databases {
		if b, ok := d.backend.(*aptevaBackend); ok {
			total += b.options.CacheBytes
			mapped += b.options.MappedCacheBytes
			open++
		}
	}
	return total, mapped, open
}

// More databases in use than fit at full cache size share the budget instead
// of closing and reopening each other on every call.
func TestActiveNativeDatabasesShareCache(t *testing.T) {
	const databases = 7
	m := manager(t) // 256 MiB budget, 64 MiB per database
	name := func(i int) string { return fmt.Sprintf("d%d", i) }
	for i := range databases {
		itemsDatabase(t, m, name(i), "aptevadb")
	}
	for range 2 {
		for i := range databases {
			checkErr(t, getItem(m, name(i)))
		}
	}
	handles := map[string]*database{}
	for i := range databases {
		d, e := m.resolve(context.Background(), "p", name(i), "", false)
		checkErr(t, e)
		handles[name(i)] = d
	}
	for range 5 {
		for i := range databases {
			checkErr(t, getItem(m, name(i)))
			if d, e := m.resolve(context.Background(), "p", name(i), "", false); e != nil || d != handles[name(i)] {
				t.Fatalf("%s was reopened: %v", name(i), e)
			}
		}
	}
	total, mapped, open := cacheTargets(m)
	if open != databases || total > 256<<20 || mapped > 256<<20 {
		t.Fatalf("%d open with %d cache and %d mapped bytes", open, total, mapped)
	}
	// A reopen for realtime keeps the share.
	enabled := true
	call(t, m, "p", "realtime_configure", Request{Database: name(0), Enabled: &enabled})
	if after, _, _ := cacheTargets(m); after != total {
		t.Fatalf("realtime changed the cache total from %d to %d", total, after)
	}

	// Databases nobody used lately no longer reduce the share.
	m.mu.Lock()
	for _, d := range m.databases {
		d.usedAt = time.Now().Add(-2 * nativeActiveWindow)
	}
	for id := range m.evicted {
		m.evicted[id] = time.Time{}
	}
	m.mu.Unlock()
	itemsDatabase(t, m, "fresh", "aptevadb")
	d, e := m.resolve(context.Background(), "p", "fresh", "", false)
	checkErr(t, e)
	if d.cacheBytes != 64<<20 {
		t.Fatalf("a database in use alone got %d cache bytes", d.cacheBytes)
	}
	if total, _, _ := cacheTargets(m); total > 256<<20 {
		t.Fatalf("cache targets exceed the budget: %d", total)
	}
}

func TestNativeCacheShareBounds(t *testing.T) {
	o := DefaultAptevaOptions()
	o.MemtableBytes = 4 << 20
	shared := o.withCache(16 << 20)
	if shared.CacheBytes != 16<<20 || shared.MappedCacheBytes != 16<<20 || shared.MemtableBytes != 1<<20 {
		t.Fatalf("%+v", shared)
	}
	if o.withCache(o.CacheBytes) != o {
		t.Fatal("a full share changed the options")
	}
	if _, e := shared.normalized(); e != nil {
		t.Fatal(e)
	}
	m := manager(t)
	if got := m.nativeCacheShare("x"); got != 64<<20 {
		t.Fatal(got)
	}
	m.evicted = map[string]time.Time{}
	for i := range 100 {
		m.evicted[fmt.Sprint(i)] = time.Now()
	}
	if got := m.nativeCacheShare("x"); got != minNativeCacheShare {
		t.Fatal(got)
	}
	m.apteva.ManagedMemoryBytes = 32 << 20
	if got := m.nativeCacheShare("x"); got != 64<<20 {
		t.Fatal(got)
	}
}
