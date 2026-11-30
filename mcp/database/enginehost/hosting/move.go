package hosting

import (
	"context"
	"errors"

	"github.com/apteva/apps/mcp/database/enginehost/engine"
)

// Source gives up a database. Finish(committed) deletes its copy; otherwise
// the database reopens where it was.
type Source interface {
	Begin(ctx context.Context) (engine.TransferManifest, error)
	Chunk(ctx context.Context, id, path string, offset int64) (engine.TransferChunk, error)
	Finish(ctx context.Context, id string, committed bool) error
}

// Sink receives a database. Commit makes it live there; Undo removes a
// committed copy when the move cannot be recorded.
type Sink interface {
	Begin(ctx context.Context, m engine.TransferManifest) error
	Chunk(ctx context.Context, id string, c engine.TransferChunk) error
	Commit(ctx context.Context, id string) error
	Abort(ctx context.Context, id string)
	Undo(ctx context.Context, id string) error
}

// Progress reports bytes copied out of the total.
type Progress func(done, total int64)

// Copy moves a closed database from src to dst. record runs after dst holds
// the database and before src deletes it; it switches the registry. Until
// record succeeds the source copy stays and reopens on failure.
func Copy(ctx context.Context, src Source, dst Sink, record func(engine.TransferManifest) error, progress Progress) (engine.TransferManifest, error) {
	m, e := src.Begin(ctx)
	if e != nil {
		return m, e
	}
	id := m.Info.ID
	// Cleanup must run even when ctx is the reason the move failed.
	cleanup := context.WithoutCancel(ctx)
	giveBack := func(err error) (engine.TransferManifest, error) {
		dst.Abort(cleanup, id)
		if fe := src.Finish(cleanup, id, false); fe != nil {
			err = errors.Join(err, fe)
		}
		return m, err
	}
	if e = dst.Begin(ctx, m); e != nil {
		return giveBack(e)
	}
	var total, done int64
	for _, f := range m.Files {
		total += f.Size
	}
	if progress != nil {
		progress(0, total)
	}
	for _, f := range m.Files {
		var offset int64
		for {
			c, e := src.Chunk(ctx, id, f.Path, offset)
			if e != nil {
				return giveBack(e)
			}
			if e = dst.Chunk(ctx, id, c); e != nil {
				return giveBack(e)
			}
			offset += int64(len(c.Data))
			done += int64(len(c.Data))
			if progress != nil {
				progress(done, total)
			}
			if c.Last {
				break
			}
			if len(c.Data) == 0 {
				return giveBack(engine.Invalid("empty piece before the end of %s", f.Path))
			}
		}
	}
	if e = dst.Commit(ctx, id); e != nil {
		return giveBack(e)
	}
	if record != nil {
		if e = record(m); e != nil {
			if ue := dst.Undo(cleanup, id); ue != nil {
				e = errors.Join(e, ue)
			}
			if fe := src.Finish(cleanup, id, false); fe != nil {
				e = errors.Join(e, fe)
			}
			return m, e
		}
	}
	// The move is recorded; a failure to delete the old copy only leaves files
	// that the source removes on its next start or next transfer.
	_ = src.Finish(cleanup, id, true)
	return m, nil
}

// LocalSource gives up a database held by Manager. Home is what the source's
// registry records after the move: the engine component now holding it, or
// empty to forget the database (an engine component's own registry).
type LocalSource struct {
	Manager     *engine.Manager
	Scope, Name string
	Home        string
}

func (s LocalSource) Begin(ctx context.Context) (engine.TransferManifest, error) {
	return s.Manager.SendBegin(ctx, s.Scope, s.Name)
}
func (s LocalSource) Chunk(_ context.Context, id, path string, offset int64) (engine.TransferChunk, error) {
	return s.Manager.SendChunk(id, path, offset, engine.TransferChunkBytes)
}
func (s LocalSource) Finish(ctx context.Context, id string, committed bool) error {
	return s.Manager.SendFinish(ctx, id, committed, s.Home)
}

// LocalSink receives a database into Manager. ReplaceStale discards a copy
// of the same database left here (engine components only).
type LocalSink struct {
	Manager      *engine.Manager
	ReplaceStale bool
}

func (s LocalSink) Begin(ctx context.Context, m engine.TransferManifest) error {
	return s.Manager.ReceiveBegin(ctx, m, s.ReplaceStale)
}
func (s LocalSink) Chunk(_ context.Context, id string, c engine.TransferChunk) error {
	return s.Manager.ReceiveChunk(id, c)
}
func (s LocalSink) Commit(ctx context.Context, id string) error {
	_, e := s.Manager.ReceiveCommit(ctx, id)
	return e
}
func (s LocalSink) Abort(_ context.Context, id string) { s.Manager.ReceiveAbort(id) }
func (s LocalSink) Undo(ctx context.Context, id string) error {
	return s.Manager.Unreceive(ctx, id)
}

// RemoteSource gives up a database held by an engine component.
type RemoteSource struct {
	Remote      *Remote
	Component   string
	Scope, Name string
}

func (s RemoteSource) Begin(ctx context.Context) (engine.TransferManifest, error) {
	var m engine.TransferManifest
	e := s.Remote.call(ctx, s.Component, "send_begin", sendBeginInput{Scope: s.Scope, Name: s.Name}, &m)
	return m, e
}
func (s RemoteSource) Chunk(ctx context.Context, id, path string, offset int64) (engine.TransferChunk, error) {
	var c engine.TransferChunk
	e := s.Remote.call(ctx, s.Component, "send_chunk", sendChunkInput{DatabaseID: id, Path: path, Offset: offset}, &c)
	return c, e
}
func (s RemoteSource) Finish(ctx context.Context, id string, committed bool) error {
	return s.Remote.call(ctx, s.Component, "send_finish", sendFinishInput{DatabaseID: id, Committed: committed}, nil)
}

// RemoteSink receives a database into an engine component.
type RemoteSink struct {
	Remote    *Remote
	Component string
}

func (s RemoteSink) Begin(ctx context.Context, m engine.TransferManifest) error {
	return s.Remote.call(ctx, s.Component, "receive_begin", receiveBeginInput{Manifest: m}, nil)
}
func (s RemoteSink) Chunk(ctx context.Context, id string, c engine.TransferChunk) error {
	return s.Remote.call(ctx, s.Component, "receive_chunk", receiveChunkInput{DatabaseID: id, Chunk: c}, nil)
}
func (s RemoteSink) Commit(ctx context.Context, id string) error {
	return s.Remote.call(ctx, s.Component, "receive_commit", idInput{DatabaseID: id}, nil)
}
func (s RemoteSink) Abort(ctx context.Context, id string) {
	_ = s.Remote.call(ctx, s.Component, "receive_abort", idInput{DatabaseID: id}, nil)
}
func (s RemoteSink) Undo(ctx context.Context, id string) error {
	return s.Remote.call(ctx, s.Component, "unreceive", idInput{DatabaseID: id}, nil)
}
