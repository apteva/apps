package main

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

const (
	privateMemoryLimit = 64 << 20
	privateReplyLimit  = 256 << 10
	privateResultTTL   = 10 * time.Minute
)

var errPrivateMemory = errors.New("Compute has no memory left for private jobs; try again later")

// privateJobs holds the only copy of a private job's input and result.
// A job is admitted with room for its largest reply, so a reply always fits.
type privateJobs struct {
	mu   sync.Mutex
	key  [32]byte
	used int64
	jobs map[int64]*privateJob
}

type privateJob struct {
	input    string
	result   json.RawMessage
	expires  time.Time // zero until the job succeeds
	reserved int64
}

func newPrivateJobs() *privateJobs {
	p := &privateJobs{jobs: make(map[int64]*privateJob)}
	_, _ = rand.Read(p.key[:]) // never returns an error
	return p
}

// fingerprint uses a key that dies with the process, so a saved value cannot
// be used to test guesses, and a retry after a restart never matches.
func (p *privateJobs) fingerprint(request []byte) string {
	mac := hmac.New(sha256.New, p.key[:])
	mac.Write(request)
	return hex.EncodeToString(mac.Sum(nil))
}

func (p *privateJobs) add(id int64, input string) error {
	p.mu.Lock()
	defer p.mu.Unlock()
	size := int64(len(input)) + privateReplyLimit
	if p.used+size > privateMemoryLimit {
		return errPrivateMemory
	}
	p.used += size
	p.jobs[id] = &privateJob{input: input, reserved: size}
	return nil
}

func (p *privateJobs) input(id int64) string {
	p.mu.Lock()
	defer p.mu.Unlock()
	if job := p.jobs[id]; job != nil {
		return job.input
	}
	return ""
}

// sent releases the input once the provider has accepted it.
func (p *privateJobs) sent(id int64) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if job := p.jobs[id]; job != nil {
		p.used -= int64(len(job.input))
		job.reserved -= int64(len(job.input))
		job.input = ""
	}
}

// finish keeps a result until it expires. A job resumed after a restart has no
// reservation, so its result is lost when memory is full.
func (p *privateJobs) finish(id int64, result json.RawMessage) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.remove(id)
	size := int64(len(result))
	if p.used+size > privateMemoryLimit {
		return
	}
	p.used += size
	p.jobs[id] = &privateJob{result: result, reserved: size, expires: time.Now().Add(privateResultTTL)}
}

func (p *privateJobs) result(id int64) (json.RawMessage, bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	job := p.jobs[id]
	if job == nil || job.expires.IsZero() || !time.Now().Before(job.expires) {
		return nil, false
	}
	return job.result, true
}

func (p *privateJobs) drop(id int64) {
	if p == nil {
		return
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	p.remove(id)
}

func (p *privateJobs) sweep(now time.Time) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for id, job := range p.jobs {
		if !job.expires.IsZero() && !now.Before(job.expires) {
			p.remove(id)
		}
	}
}

func (p *privateJobs) remove(id int64) {
	if job := p.jobs[id]; job != nil {
		p.used -= job.reserved
		delete(p.jobs, id)
	}
}

// attach adds the in-memory result for the app that owns the job. Dashboard
// handlers never call it.
func (p *privateJobs) attach(job *ComputeJob) *ComputeJob {
	if job == nil || !job.Private {
		return job
	}
	available := false
	if job.Status == statusOK {
		job.Result, available = p.result(job.ID)
	}
	job.ResultAvailable = &available
	return job
}

// failUnsentPrivate ends private jobs whose input disappears with the process.
// Jobs that may have been sent keep their state for the dispatcher to settle.
func failUnsentPrivate(app *sdk.AppCtx) error {
	now := timestamp()
	rows, err := app.AppDB().Query(`UPDATE compute_jobs SET
		status=CASE WHEN status='cancelling' THEN 'cancelled' ELSE 'failed' END,
		error=CASE WHEN status='cancelling' THEN '' ELSE 'Compute restarted before sending this private job.' END,
		phase='',completed_at=?,updated_at=?
		WHERE private=1 AND status IN ('queued','running','cancelling') AND (status='queued' OR phase IN (?,?))
		RETURNING `+jobColumns+`, '', '', 0, ''`, now, now, phasePreparing, phaseSubmitRetry)
	if err != nil {
		return err
	}
	jobs, err := scanJobs(rows)
	if err != nil {
		return err
	}
	for _, job := range jobs {
		emitJob(app, job.Status, job)
	}
	return nil
}

func scanJobs(rows *sql.Rows) ([]*ComputeJob, error) {
	defer rows.Close()
	jobs := make([]*ComputeJob, 0)
	for rows.Next() {
		job, err := scanJob(rows)
		if err != nil {
			return nil, err
		}
		jobs = append(jobs, job)
	}
	return jobs, rows.Err()
}
