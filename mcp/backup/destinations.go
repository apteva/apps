package main

// Destination — pluggable backup target.
//
// Each Destination knows how to:
//   - Put bytes (the snapshot tar.gz) and return a remote_key + size
//   - Get bytes back by remote_key (for restore)
//   - List existing keys and Delete one (for retention pruning)
//
// Two implementations:
//   - local: writes under a host directory; the simplest possible backup.
//   - s3: AWS S3 and Cloudflare R2. Credentials are read on demand through
//     the SDK's restricted connection credential API and never stored here.

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	sdk "github.com/apteva/app-sdk"
	"github.com/minio/minio-go/v7"
	"github.com/minio/minio-go/v7/pkg/credentials"
)

type Destination_writer interface { // disambiguates from the DB row type
	Put(ctx context.Context, key string, body io.Reader, size int64) error
	Get(ctx context.Context, key string) (io.ReadCloser, error)
	List(ctx context.Context, prefix string) ([]storedObject, error)
	Delete(ctx context.Context, key string) error
	Check(ctx context.Context) error
}

type storedObject struct {
	Key      string
	Size     int64
	Modified time.Time
}

type contextReader struct {
	ctx context.Context
	r   io.Reader
}

func (r contextReader) Read(p []byte) (int, error) {
	if err := r.ctx.Err(); err != nil {
		return 0, err
	}
	n, err := r.r.Read(p)
	if n > 0 {
		progressFrom(r.ctx).touch()
	}
	return n, err
}

const (
	kindLocal      = "local"
	kindS3         = "s3"
	kindStorageApp = "storage_app"
)

func validateDestination(d *Destination) error {
	d.Name = strings.TrimSpace(d.Name)
	d.Kind = strings.TrimSpace(d.Kind)
	if d.Name == "" {
		return errors.New("name required")
	}
	if d.Kind == "" {
		return errors.New("kind required")
	}
	switch d.Kind {
	case kindLocal:
		var c localConfig
		if err := json.Unmarshal(d.Config, &c); err != nil {
			return fmt.Errorf("local config: %w", err)
		}
		// Empty path is allowed: the runner fills in a default rooted
		// at the install's writable data dir (`<DataDir>/backups`).
		if c.Path != "" && !filepath.IsAbs(c.Path) {
			return errors.New("local path must be absolute (or leave blank for the default under the install's data dir)")
		}
	case kindS3:
		var c s3Config
		if err := json.Unmarshal(d.Config, &c); err != nil {
			return fmt.Errorf("s3 config: %w", err)
		}
		if c.Bucket == "" {
			return errors.New("s3 destination requires {\"bucket\": ...}")
		}
		// Credentials, endpoint, and region live on the bound
		// cloud_storage integration. The row records the binding ID so a
		// later global rebind cannot silently redirect existing backups.
	case kindStorageApp:
		return errors.New("storage_app destinations are not supported")
	default:
		return fmt.Errorf("unknown destination kind %q", d.Kind)
	}
	return nil
}

// openDestination instantiates a writer for the row. Cloud (kindS3)
// destinations resolve credentials via the bound cloud_storage role on
// the install — none of the operator's S3 keys ever land in backup's
// own DB.
func openDestination(d *Destination, ctx *sdk.AppCtx, defaultLocalDir string) (Destination_writer, error) {
	switch d.Kind {
	case kindLocal:
		var c localConfig
		if err := json.Unmarshal(d.Config, &c); err != nil {
			return nil, err
		}
		if c.Path == "" {
			if defaultLocalDir == "" {
				return nil, errors.New("local destination has no path and no default available")
			}
			c.Path = defaultLocalDir
		}
		if ctx != nil && ctx.DataDir() != "" {
			rel, err := filepath.Rel(c.Path, ctx.DataDir())
			if err == nil && (rel == "." || rel != ".." && !strings.HasPrefix(rel, ".."+string(filepath.Separator))) {
				return nil, errors.New("local destination must not contain the app data directory")
			}
		}
		if err := os.MkdirAll(c.Path, 0o755); err != nil {
			return nil, fmt.Errorf("local dest mkdir %s: %w", c.Path, err)
		}
		if err := os.WriteFile(filepath.Join(c.Path, ".apteva-backup-destination"), []byte("Backup object storage; excluded from platform snapshots.\n"), 0600); err != nil {
			return nil, fmt.Errorf("mark backup destination: %w", err)
		}
		return &localDest{cfg: c}, nil
	case kindS3:
		var c s3Config
		if err := json.Unmarshal(d.Config, &c); err != nil {
			return nil, err
		}
		bound := ctx.IntegrationFor("cloud_storage")
		if bound == nil {
			return nil, errors.New("s3 destination has no cloud storage connection bound")
		}
		if d.ConnectionID != 0 && d.ConnectionID != bound.ConnectionID {
			return nil, fmt.Errorf("s3 destination %q uses connection %d, but cloud_storage is currently bound to connection %d", d.Name, d.ConnectionID, bound.ConnectionID)
		}
		return newCloudDest(ctx, bound, c)
	default:
		return nil, fmt.Errorf("unsupported destination kind %q", d.Kind)
	}
}

// ─── local ──────────────────────────────────────────────────────────

type localConfig struct {
	Path string `json:"path"`
}

type localDest struct {
	cfg localConfig
}

func (d *localDest) pathForKey(key string) (string, error) {
	clean := filepath.Clean(strings.TrimSpace(key))
	if clean == "." || filepath.IsAbs(clean) || clean == ".." || strings.HasPrefix(clean, ".."+string(filepath.Separator)) {
		return "", fmt.Errorf("invalid backup object key %q", key)
	}
	return filepath.Join(d.cfg.Path, clean), nil
}

func (d *localDest) Put(ctx context.Context, key string, body io.Reader, size int64) error {
	dst, err := d.pathForKey(key)
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(dst), 0o755); err != nil {
		return err
	}
	if size < 0 {
		size = 0
	}
	if err := requireDiskSpace(filepath.Dir(dst), size); err != nil {
		return err
	}
	removeStalePartialObjects(filepath.Dir(dst))
	tmp := dst + ".tmp"
	f, err := os.OpenFile(tmp, os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.Remove(tmp)
		}
	}()
	if _, err := io.Copy(&archiveDiskWriter{ctx: ctx, out: f, path: filepath.Dir(dst), remaining: 1 << 40}, contextReader{ctx: ctx, r: body}); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return err
	}
	if err := f.Close(); err != nil {
		return err
	}
	if err := os.Rename(tmp, dst); err != nil {
		return err
	}
	committed = true
	return nil
}

func (d *localDest) Check(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	f, err := os.CreateTemp(d.cfg.Path, ".apteva-backup-check-*")
	if err != nil {
		return fmt.Errorf("local destination is not writable: %w", err)
	}
	name := f.Name()
	defer os.Remove(name)
	if _, err := f.Write([]byte("ok")); err != nil {
		_ = f.Close()
		return fmt.Errorf("local destination is not writable: %w", err)
	}
	if err := f.Sync(); err != nil {
		_ = f.Close()
		return fmt.Errorf("local destination sync: %w", err)
	}
	return f.Close()
}

func (d *localDest) Get(_ context.Context, key string) (io.ReadCloser, error) {
	path, err := d.pathForKey(key)
	if err != nil {
		return nil, err
	}
	return os.Open(path)
}

func (d *localDest) List(ctx context.Context, prefix string) ([]storedObject, error) {
	out := []storedObject{}
	root := d.cfg.Path
	walkRoot := root
	if strings.TrimSpace(prefix) != "" {
		var err error
		walkRoot, err = d.pathForKey(strings.TrimSuffix(prefix, "/"))
		if err != nil {
			return nil, err
		}
	}
	if _, err := os.Stat(walkRoot); os.IsNotExist(err) {
		return out, nil
	}
	err := filepath.Walk(walkRoot, func(path string, info os.FileInfo, err error) error {
		if ctxErr := ctx.Err(); ctxErr != nil {
			return ctxErr
		}
		if err != nil {
			return err
		}
		if info.IsDir() {
			return nil
		}
		rel, _ := filepath.Rel(root, path)
		rel = filepath.ToSlash(rel)
		out = append(out, storedObject{Key: rel, Size: info.Size(), Modified: info.ModTime()})
		return nil
	})
	if err != nil {
		return nil, err
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Modified.Equal(out[j].Modified) {
			return out[i].Key > out[j].Key
		}
		return out[i].Modified.After(out[j].Modified)
	})
	return out, nil
}

func (d *localDest) Delete(_ context.Context, key string) error {
	path, err := d.pathForKey(key)
	if err != nil {
		return err
	}
	err = os.Remove(path)
	if os.IsNotExist(err) {
		return nil
	}
	return err
}

// ─── cloud (s3-compatible via integration) ─────────────────────────

type s3Config struct {
	Bucket    string `json:"bucket"`
	KeyPrefix string `json:"key_prefix,omitempty"` // "prod/" → all keys land under prod/
}

type cloudDest struct {
	cfg    s3Config
	client *minio.Client
	region string
}

func (d *cloudDest) prefixedKey(key string) string {
	if d.cfg.KeyPrefix == "" {
		return key
	}
	return strings.TrimSuffix(d.cfg.KeyPrefix, "/") + "/" + key
}

func newCloudDest(ctx *sdk.AppCtx, bound *sdk.BoundIntegration, cfg s3Config) (*cloudDest, error) {
	creds, err := ctx.PlatformAPI().GetConnectionCredentials(bound.ConnectionID)
	if err != nil {
		return nil, fmt.Errorf("read cloud storage credentials: %w", err)
	}
	access := strings.TrimSpace(creds.Fields["access_key_id"])
	secret := strings.TrimSpace(creds.Fields["secret_access_key"])
	if access == "" || secret == "" {
		return nil, errors.New("cloud storage connection is missing access_key_id or secret_access_key")
	}
	region := strings.TrimSpace(creds.Fields["region"])
	endpoint := ""
	lookup := minio.BucketLookupAuto
	switch creds.Slug {
	case "aws-s3":
		if region == "" {
			region = "us-east-1"
		}
		endpoint = "s3." + region + ".amazonaws.com"
	case "cloudflare-r2":
		accountID := strings.TrimSpace(creds.Fields["account_id"])
		if accountID == "" {
			return nil, errors.New("Cloudflare R2 connection is missing account_id")
		}
		if region == "" {
			region = "auto"
		}
		endpoint = accountID + ".r2.cloudflarestorage.com"
		lookup = minio.BucketLookupDNS
	default:
		return nil, fmt.Errorf("unsupported cloud storage connection %q", creds.Slug)
	}
	client, err := minio.New(endpoint, &minio.Options{
		Creds:  credentials.NewStaticV4(access, secret, strings.TrimSpace(creds.Fields["session_token"])),
		Secure: true, Region: region, BucketLookup: lookup,
	})
	if err != nil {
		return nil, fmt.Errorf("create S3 client: %w", err)
	}
	return &cloudDest{cfg: cfg, client: client, region: region}, nil
}

type uploadSizeContextKey struct{}

// Unknown-length encrypted streams still have a known plaintext upper bound.
// Size parts for S3's 10,000-part ceiling without buffering the full object.
func cloudUploadParts(size int64) (uint64, uint) {
	part := int64(16 << 20)
	if size > 0 {
		upper := size + size/1024 + (1 << 20)
		needed := (upper + 9998) / 9999
		needed = ((needed + (1 << 20) - 1) / (1 << 20)) * (1 << 20)
		if needed > part {
			part = needed
		}
	}
	threads := uint(2)
	if part > 16<<20 {
		threads = 1
	}
	return uint64(part), threads
}
func (d *cloudDest) Put(ctx context.Context, key string, body io.Reader, size int64) error {
	hint := size
	if n, ok := ctx.Value(uploadSizeContextKey{}).(int64); ok {
		hint = n
	}
	part, threads := cloudUploadParts(hint)
	if err := requireMemoryHeadroom(int64(part)*int64(threads) + (128 << 20)); err != nil {
		return err
	}
	if size <= 0 {
		size = -1
	}
	_, err := d.client.PutObject(ctx, d.cfg.Bucket, d.prefixedKey(key), body, size, minio.PutObjectOptions{
		ContentType: "application/octet-stream", PartSize: part, NumThreads: threads, ConcurrentStreamParts: true,
	})
	if err != nil {
		return fmt.Errorf("S3 put %s: %w", key, err)
	}
	return nil
}

func (d *cloudDest) Check(ctx context.Context) error {
	exists, err := d.client.BucketExists(ctx, d.cfg.Bucket)
	if err != nil {
		return fmt.Errorf("check S3 bucket %s: %w", d.cfg.Bucket, err)
	}
	if !exists {
		return fmt.Errorf("S3 bucket %s does not exist or is not accessible", d.cfg.Bucket)
	}
	probeKey := d.prefixedKey(fmt.Sprintf(".apteva-backup-check-%d", time.Now().UnixNano()))
	if _, err := d.client.PutObject(ctx, d.cfg.Bucket, probeKey, bytes.NewReader([]byte("ok")), 2, minio.PutObjectOptions{
		ContentType: "application/octet-stream",
	}); err != nil {
		return fmt.Errorf("write S3 bucket %s: %w", d.cfg.Bucket, err)
	}
	if err := d.client.RemoveObject(ctx, d.cfg.Bucket, probeKey, minio.RemoveObjectOptions{}); err != nil {
		return fmt.Errorf("clean up S3 bucket check %s: %w", d.cfg.Bucket, err)
	}
	return nil
}

func (d *cloudDest) Get(ctx context.Context, key string) (io.ReadCloser, error) {
	object, err := d.client.GetObject(ctx, d.cfg.Bucket, d.prefixedKey(key), minio.GetObjectOptions{})
	if err != nil {
		return nil, fmt.Errorf("S3 get %s: %w", key, err)
	}
	if _, err := object.Stat(); err != nil {
		_ = object.Close()
		return nil, fmt.Errorf("S3 stat %s: %w", key, err)
	}
	return object, nil
}

func (d *cloudDest) List(ctx context.Context, keyPrefix string) ([]storedObject, error) {
	out := []storedObject{}
	prefix := strings.TrimSuffix(d.cfg.KeyPrefix, "/")
	if prefix != "" {
		prefix += "/"
	}
	destinationPrefix := prefix
	prefix += strings.TrimPrefix(keyPrefix, "/")
	for object := range d.client.ListObjects(ctx, d.cfg.Bucket, minio.ListObjectsOptions{Prefix: prefix, Recursive: true}) {
		if object.Err != nil {
			return nil, fmt.Errorf("S3 list: %w", object.Err)
		}
		key := strings.TrimPrefix(object.Key, destinationPrefix)
		out = append(out, storedObject{Key: key, Size: object.Size, Modified: object.LastModified})
	}
	sort.Slice(out, func(i, j int) bool {
		if out[i].Modified.Equal(out[j].Modified) {
			return out[i].Key > out[j].Key
		}
		return out[i].Modified.After(out[j].Modified)
	})
	return out, nil
}

func (d *cloudDest) Delete(ctx context.Context, key string) error {
	if err := d.client.RemoveObject(ctx, d.cfg.Bucket, d.prefixedKey(key), minio.RemoveObjectOptions{}); err != nil {
		return fmt.Errorf("S3 delete %s: %w", key, err)
	}
	return nil
}

// removeStalePartialObjects deletes upload leftovers from a killed process.
// An active write updates its file continuously and fails after the idle
// window, so a .tmp untouched for twice that long cannot be in flight.
func removeStalePartialObjects(dir string) {
	cutoff := time.Now().Add(-2 * transferIdleTimeout)
	for _, pattern := range []string{"*.tar.gz.tmp", "*.tar.gz.age.tmp"} {
		matches, _ := filepath.Glob(filepath.Join(dir, pattern))
		for _, path := range matches {
			if info, err := os.Lstat(path); err == nil && info.Mode().IsRegular() && info.ModTime().Before(cutoff) {
				_ = os.Remove(path)
			}
		}
	}
}
