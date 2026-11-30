// Package hosting runs the Database engine in an Apteva owned component and
// lets the Database app place databases in such components.
package hosting

import (
	"strconv"
	"strings"

	"github.com/apteva/apps/mcp/database/enginehost/engine"
)

// ManagerOptions reads the engine settings shared by Database and its engine
// components from app config, falling back to environment variables.
func ManagerOptions(config map[string]string, getenv func(string) string) (engine.ManagerOptions, error) {
	value := func(name, env string) string {
		if v := strings.TrimSpace(config[name]); v != "" {
			return v
		}
		return strings.TrimSpace(getenv(env))
	}
	options := engine.ManagerOptions{SQLiteDurability: value("durability_profile", "DATABASE_DURABILITY_PROFILE")}
	if options.SQLiteDurability == "" {
		options.SQLiteDurability = "durable"
	}
	options.AggregateReuseMode = value("aggregate_reuse_mode", "DATABASE_AGGREGATE_REUSE_MODE")
	native := engine.DefaultAptevaOptions()
	if mode := value("aptevadb_sync_mode", "DATABASE_APTEVADB_SYNC_MODE"); mode != "" {
		if mode != "full" && mode != "barrier" && mode != "os" {
			return options, engine.Invalid("aptevadb_sync_mode must be full, barrier or os")
		}
		native.SyncMode = mode
	}
	for _, item := range []struct {
		name, env string
		min, max  int64
		set       func(int64)
	}{
		{"aptevadb_mapped_cache_mib", "DATABASE_APTEVADB_MAPPED_CACHE_MIB", 0, 8192, func(n int64) { native.MappedCacheBytes = n << 20 }},
		{"aptevadb_managed_memory_mib", "DATABASE_APTEVADB_MANAGED_MEMORY_MIB", 0, 8192, func(n int64) { native.ManagedMemoryBytes = n << 20 }},
		{"aptevadb_aggregate_disk_mib", "DATABASE_APTEVADB_AGGREGATE_DISK_MIB", 0, 8192, func(n int64) { native.AggregateDiskBytes = n << 20 }},
		{"aptevadb_max_groups", "DATABASE_APTEVADB_MAX_GROUPS", 1, 16777216, func(n int64) { native.AggregateMaxGroups = int(n) }},
		{"aptevadb_total_cache_mib", "DATABASE_APTEVADB_TOTAL_CACHE_MIB", 0, 8192, func(n int64) { options.AptevaCacheBudgetBytes = n << 20 }},
		{"aptevadb_max_concurrent_queries", "DATABASE_APTEVADB_MAX_CONCURRENT_QUERIES", 1, 64, func(n int64) { options.MaxConcurrentAptevaQueries = int(n) }},
		{"aptevadb_memtable_mib", "DATABASE_APTEVADB_MEMTABLE_MIB", 0, 256, func(n int64) { native.MemtableBytes = n << 20 }},
		{"aptevadb_cache_mib", "DATABASE_APTEVADB_CACHE_MIB", 0, 1024, func(n int64) { native.CacheBytes = n << 20 }},
		{"aptevadb_aggregate_workers", "DATABASE_APTEVADB_AGGREGATE_WORKERS", 1, 64, func(n int64) { native.AggregateWorkers = int(n) }},
		{"aptevadb_query_memory_mib", "DATABASE_APTEVADB_QUERY_MEMORY_MIB", 1, 256, func(n int64) { native.QueryWorkBytes = int(n) << 20 }},
	} {
		v := value(item.name, item.env)
		if v == "" {
			continue
		}
		n, e := strconv.ParseInt(v, 10, 32)
		if e != nil || n < item.min || n > item.max {
			return options, engine.Invalid("%s must be %d–%d", item.name, item.min, item.max)
		}
		item.set(n)
	}
	if options.AptevaCacheBudgetBytes == 0 {
		options.AptevaCacheBudgetBytes = max(256<<20, native.CacheBytes)
	}
	if options.AptevaCacheBudgetBytes < native.CacheBytes {
		return options, engine.Invalid("aptevadb_total_cache_mib must cover one database cache")
	}
	if options.MaxConcurrentAptevaQueries == 0 {
		options.MaxConcurrentAptevaQueries = engine.DefaultMaxConcurrentAptevaQueries
	}
	options.Apteva = &native
	return options, nil
}
