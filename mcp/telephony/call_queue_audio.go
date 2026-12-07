package main

import (
	"context"
	"crypto/sha256"
	"database/sql"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strconv"
	"strings"
	"sync"
	"time"

	sdk "github.com/apteva/app-sdk"
)

// What a queued caller hears, independent of the carrier: the queue's own
// music or the project's hold music, the entry message, and the periodic and
// position messages.

const (
	queueMusicMaxSeconds = 300
	queueAudioCacheTTL   = 10 * time.Minute
	queueAudioCacheBytes = 64 << 20
)

// queueAudioSource is a Storage file or an HTTPS URL. The zero value is
// silence.
type queueAudioSource struct {
	project string
	fileID  int64
	url     string
}

func (s queueAudioSource) none() bool { return s.fileID == 0 && s.url == "" }

func (s queueAudioSource) key() string {
	if s.fileID > 0 {
		return fmt.Sprintf("file:%s:%d", s.project, s.fileID)
	}
	return "url:" + s.url
}

// carrierURL is a URL a carrier can fetch itself (Telnyx play_audio, Twilio
// <Play>). Storage files get a signed proxy URL.
func (s queueAudioSource) carrierURL(ctx *sdk.AppCtx) (string, error) {
	if s.fileID > 0 {
		return holdMusicFromStorage(ctx, s.project, s.fileID)
	}
	return s.url, nil
}

// queueMusicSource is the queue's music, or the project's hold music when the
// queue has none of its own. Music turned off is silence.
func (a *App) queueMusicSource(project string, s queueSettings) (queueAudioSource, error) {
	switch {
	case s.Music.Off:
		return queueAudioSource{}, nil
	case s.Music.StorageFileID > 0:
		return queueAudioSource{project: project, fileID: s.Music.StorageFileID}, nil
	case s.Music.URL != "":
		return queueAudioSource{project: project, url: s.Music.URL}, nil
	}
	var url string
	var file int64
	err := a.db().db.QueryRow(`SELECT hold_music_url,hold_music_storage_file_id FROM call_control_settings WHERE project_id=?`, project).Scan(&url, &file)
	if errors.Is(err, sql.ErrNoRows) {
		return queueAudioSource{}, nil
	}
	if err != nil {
		return queueAudioSource{}, err
	}
	if file > 0 {
		return queueAudioSource{project: project, fileID: file}, nil
	}
	return queueAudioSource{project: project, url: url}, nil
}

// queuePositionText fills {position} in the queue's position message.
func queuePositionText(template string, position int) string {
	return strings.ReplaceAll(template, "{position}", strconv.Itoa(position))
}

// queueCallerPosition is the call's current place in its queue, 0 when it is
// no longer waiting.
func (a *App) queueCallerPosition(callID string) int {
	entry, err := a.activeQueueEntry(callID)
	if err != nil || entry == nil {
		return 0
	}
	position, _ := queuePosition(a.db().db, *entry)
	return position
}

// ─── Decoded audio for direct SIP ──────────────────────────────────────────

// loadQueueAudio fetches and decodes a source to 24 kHz mono PCM. Tests
// replace it to avoid Storage and the network.
var loadQueueAudio = func(ctx context.Context, src queueAudioSource, maxSeconds int) ([]int16, error) {
	var path string
	var err error
	if src.fileID > 0 {
		path, _, err = newRecordingStorageClient().download(ctx, src.project, src.fileID, "wav")
	} else {
		if err = validHoldMusicURL(src.url); err != nil {
			return nil, err
		}
		path, _, err = downloadProviderMedia(ctx, src.url, "wav", "", "")
	}
	if err != nil {
		return nil, err
	}
	defer os.Remove(path)
	return readLocalAudio(path, maxSeconds, true)
}

type queueAudioCacheEntry struct {
	pcm []int16
	at  time.Time
}

// Every caller in a queue hears the same music and messages; decoding and
// synthesis run once per source for all of them.
var queueAudioCache = struct {
	sync.Mutex
	items map[string]queueAudioCacheEntry
	bytes int
}{items: map[string]queueAudioCacheEntry{}}

func cachedQueueAudio(key string, load func() ([]int16, error)) ([]int16, error) {
	now := time.Now()
	queueAudioCache.Lock()
	if e, ok := queueAudioCache.items[key]; ok && now.Sub(e.at) < queueAudioCacheTTL {
		queueAudioCache.Unlock()
		return e.pcm, nil
	}
	queueAudioCache.Unlock()
	pcm, err := load()
	if err != nil {
		return nil, err
	}
	queueAudioCache.Lock()
	defer queueAudioCache.Unlock()
	if old, ok := queueAudioCache.items[key]; ok {
		queueAudioCache.bytes -= len(old.pcm) * 2
	}
	queueAudioCache.items[key] = queueAudioCacheEntry{pcm: pcm, at: now}
	queueAudioCache.bytes += len(pcm) * 2
	for queueAudioCache.bytes > queueAudioCacheBytes && len(queueAudioCache.items) > 1 {
		oldest, oldestAt := "", time.Time{}
		for k, e := range queueAudioCache.items {
			if k != key && (oldest == "" || e.at.Before(oldestAt)) {
				oldest, oldestAt = k, e.at
			}
		}
		queueAudioCache.bytes -= len(queueAudioCache.items[oldest].pcm) * 2
		delete(queueAudioCache.items, oldest)
	}
	return pcm, nil
}

// queueSIPAudio renders one call's queue audio for direct SIP.
type queueSIPAudio struct {
	app    *App
	appCtx *sdk.AppCtx
	cfg    localMediaSettings
	voice  string
}

// speech is 24 kHz PCM for a text, shared by every caller with the same
// speech settings.
func (q queueSIPAudio) speech(ctx context.Context, text string) ([]int16, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, nil
	}
	settings, _ := json.Marshal(q.cfg)
	sum := sha256.Sum256([]byte(q.appCtx.CurrentProject() + "\x00" + string(settings) + "\x00" + q.voice + "\x00" + text))
	return cachedQueueAudio("speech:"+hex.EncodeToString(sum[:]), func() ([]int16, error) {
		return q.app.renderLocalSpeech(ctx, q.appCtx, q.cfg, text, q.voice)
	})
}

// message is 24 kHz PCM for a queue message: a recording or spoken text.
func (q queueSIPAudio) message(ctx context.Context, m queueMessage) ([]int16, error) {
	if m.StorageFileID > 0 {
		src := queueAudioSource{project: q.appCtx.CurrentProject(), fileID: m.StorageFileID}
		return cachedQueueAudio(src.key()+":24000", func() ([]int16, error) { return loadQueueAudio(ctx, src, 120) })
	}
	return q.speech(ctx, m.Text)
}

// music is the looping music at the media's sample rate, nil for silence.
func (q queueSIPAudio) music(ctx context.Context, s queueSettings, rate int) ([]int16, error) {
	src, err := q.app.queueMusicSource(q.appCtx.CurrentProject(), s)
	if err != nil || src.none() {
		return nil, err
	}
	return cachedQueueAudio(src.key()+":"+strconv.Itoa(rate), func() ([]int16, error) {
		pcm, err := loadQueueAudio(ctx, src, queueMusicMaxSeconds)
		if err != nil {
			return nil, err
		}
		pcm = newPCMResampler(24000, rate).Process(pcm)
		if len(pcm) == 0 {
			return nil, errors.New("empty queue music")
		}
		return pcm, nil
	})
}

// periodic is the periodic message and, when enabled, the caller's position,
// as 24 kHz PCM. Parts that fail to render are left out.
func (q queueSIPAudio) periodic(ctx context.Context, s queueSettings, callID string) []int16 {
	var out []int16
	p := s.PeriodicMessage
	if m := (queueMessage{Text: p.Text, StorageFileID: p.StorageFileID}); !m.empty() {
		pcm, err := q.message(ctx, m)
		if err != nil {
			q.appCtx.Logger().Warn("queue periodic message unavailable", "call", callID, "err", err)
		}
		out = append(out, pcm...)
	}
	if p.AnnouncePosition {
		if position := q.app.queueCallerPosition(callID); position > 0 {
			pcm, err := q.speech(ctx, queuePositionText(p.PositionText, position))
			if err != nil {
				q.appCtx.Logger().Warn("queue position message unavailable", "call", callID, "err", err)
			}
			out = append(out, pcm...)
		}
	}
	return out
}
