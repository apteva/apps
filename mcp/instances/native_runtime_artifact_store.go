package main

import (
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"

	sdk "github.com/apteva/app-sdk"
)

const (
	nativeMaxArtifacts                 = 128
	nativeDefaultArtifactStore   int64 = 2 << 30
	nativeDefaultArtifactReserve int64 = 256 << 20
)

type nativeArtifactLimits struct {
	MaxBytes     int64 `json:"max_bytes"`
	ReserveBytes int64 `json:"reserve_bytes"`
}

func loadNativeArtifactLimits(config sdk.Config) (nativeArtifactLimits, error) {
	l := nativeArtifactLimits{nativeDefaultArtifactStore, nativeDefaultArtifactReserve}
	for key, dst := range map[string]*int64{
		"native_artifact_store_max_bytes":     &l.MaxBytes,
		"native_artifact_store_reserve_bytes": &l.ReserveBytes,
	} {
		env := "APTEVA_" + strings.ToUpper(key)
		raw, ok := os.LookupEnv(env)
		if !ok {
			raw = config.Get(key)
			if raw == "" {
				continue
			}
		}
		n, err := strconv.ParseInt(raw, 10, 64)
		// 128 packages of 512 MiB is the most the store could ever hold.
		if err != nil || n <= 0 {
			return l, fmt.Errorf("%s (%s) must be a positive number of bytes", key, env)
		}
		if dst == &l.MaxBytes && n > nativeMaxArtifacts*nativeMaxArtifact {
			return l, fmt.Errorf("%s (%s) must be between 1 and %d bytes", key, env, nativeMaxArtifacts*nativeMaxArtifact)
		}
		*dst = n
	}
	return l, nil
}

type nativeArtifactStore struct {
	nativeArtifactLimits
	Used          int64  `json:"used_bytes"`
	Count         int    `json:"package_count"`
	MaxPackages   int    `json:"max_packages"`
	Sealed        int    `json:"sealed_count"`
	Incomplete    int    `json:"incomplete_count"`
	DiskAvailable *int64 `json:"disk_available_bytes"`
}

type artifactQuery interface {
	QueryRow(string, ...any) *sql.Row
}

// Use the filesystem holding the store, including a separately mounted artifacts directory.
func (b *nativeBackend) artifactStore(q artifactQuery) (nativeArtifactStore, error) {
	s := nativeArtifactStore{nativeArtifactLimits: b.artifactLimits, MaxPackages: nativeMaxArtifacts}
	if s.MaxBytes == 0 {
		s.nativeArtifactLimits = nativeArtifactLimits{nativeDefaultArtifactStore, nativeDefaultArtifactReserve}
	}
	err := q.QueryRow(`SELECT COALESCE(sum(bytes),0),count(*),COALESCE(sum(sealed),0) FROM native_artifacts`).Scan(&s.Used, &s.Count, &s.Sealed)
	if err != nil {
		return s, err
	}
	s.Incomplete = s.Count - s.Sealed
	free := b.artifactDiskFree
	if free == nil {
		free = nativeDiskAvailable
	}
	path := filepath.Join(b.root, "artifacts")
	if _, err := os.Stat(path); errors.Is(err, os.ErrNotExist) {
		path = b.root
	}
	if n, err := free(path); err == nil && n >= 0 {
		s.DiskAvailable = &n
	}
	return s, nil
}

type artifactProblem struct {
	Status      int    `json:"-"`
	Code        string `json:"code"`
	Message     string `json:"message"`
	Required    int64  `json:"required_bytes"`
	Limit       int64  `json:"limit_bytes"`
	Available   int64  `json:"available_bytes"`
	Outstanding int64  `json:"outstanding_bytes,omitempty"`
	nativeArtifactStore
}

func (p *artifactProblem) Error() string { return p.Message }

func (s nativeArtifactStore) problem(code, message string, size int64) *artifactProblem {
	return &artifactProblem{
		Status: http.StatusInsufficientStorage, Code: code, Message: message,
		Required: size, Limit: s.MaxBytes, Available: max(0, s.MaxBytes-s.Used),
		nativeArtifactStore: s,
	}
}
func (s nativeArtifactStore) checkDisk(size, outstanding int64) error {
	if s.DiskAvailable == nil {
		p := s.problem("artifact_disk_check_failed", "Cannot determine available package disk space", size)
		p.Status = http.StatusServiceUnavailable
		return p
	}
	if *s.DiskAvailable-s.ReserveBytes < size+outstanding {
		p := s.problem("artifact_disk_space_low", "Insufficient disk space after package reservations and disk reserve", size)
		p.Outstanding = outstanding
		p.Available = max(0, *s.DiskAvailable-s.ReserveBytes-outstanding)
		return p
	}
	return nil
}

// Registration reserves the full declared size. Statfs already accounts for
// successfully renamed files, so only missing bytes need a disk reservation.
// Called under artifactMu on admission, never on a describe or each file PUT.
func (b *nativeBackend) outstandingArtifactBytes(tx *sql.Tx) (int64, error) {
	rows, err := tx.Query("SELECT metadata FROM native_artifacts WHERE sealed=0")
	if err != nil {
		return 0, err
	}
	defer rows.Close()
	var pending int64
	for rows.Next() {
		var raw string
		var a nativeArtifact
		if err := rows.Scan(&raw); err != nil {
			return 0, err
		}
		if err := json.Unmarshal([]byte(raw), &a); err != nil {
			return 0, err
		}
		size, err := validateNativeArtifact(a)
		if err != nil {
			return 0, err
		}
		pending += size
		root, err := os.OpenRoot(b.artifactDir(a.ID))
		if errors.Is(err, os.ErrNotExist) {
			continue
		}
		if err != nil {
			return 0, err
		}
		for _, f := range a.Files {
			if info, err := root.Lstat(f.Path); err == nil && info.Mode().IsRegular() && info.Size() == f.Size {
				pending -= f.Size
			}
		}
		root.Close()
	}
	return pending, rows.Err()
}

const artifactStorePath = "/api/instances-artifact-store"

func (a *App) handleArtifactStore(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodGet {
		http.Error(w, "GET required", http.StatusMethodNotAllowed)
		return
	}
	if globalCtx == nil {
		http.Error(w, "Instances unavailable", http.StatusServiceUnavailable)
		return
	}
	b, err := nativeFor(globalCtx)
	if err != nil {
		http.Error(w, "Native backend unavailable", http.StatusServiceUnavailable)
		return
	}
	s, err := b.artifactStore(b.db)
	if err != nil {
		http.Error(w, "Native package storage unavailable", http.StatusServiceUnavailable)
		return
	}
	w.Header().Set("Cache-Control", "no-store")
	writeNative(w, s)
}
