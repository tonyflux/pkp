package services

import (
	"context"
	"encoding/base64"
	"slices"
	"strings"
	"time"

	"github.com/tonyflux/pkp/internal/audiotags"
	"github.com/tonyflux/pkp/internal/i18n"
)

// Music playback: what a music file says about itself, for the music
// page. The file's own header is read once more, on a connection of its
// own to the stream proxy, never through mpv: FFmpeg has the tags and the
// embedded cover as soon as the header is parsed.

// AudioDetails is the playing music file's own description. Empty fields
// are unknown; Cover is a data: URL, "" when the file carries no picture.
type AudioDetails struct {
	FileID string `json:"fileId"`
	Title  string `json:"title"`
	Artist string `json:"artist"`
	Album  string `json:"album"`
	Date   string `json:"date"`
	Cover  string `json:"cover"`
}

// audioRead bounds one read of a header: a remote MP4 may need its moov
// from the end of the file.
const audioRead = 20 * time.Second

// One read per playback, protected by p.mu. A new open (even of the same
// file ID in another account) drops it; a quality switch does not.
type audioMemo struct {
	done    chan struct{}
	cancel  context.CancelFunc
	details AudioDetails
	err     error
}

func (m *audioMemo) finish(details AudioDetails, err error) {
	m.details, m.err = details, err
	if m.done != nil {
		m.cancel()
		close(m.done)
		m.done, m.cancel = nil, nil
	}
}

func (p *PlayerService) dropAudioLocked() {
	if p.audio != nil {
		p.audio.finish(AudioDetails{}, errNotPlaying)
		p.audio = nil
	}
}

var errNotPlaying = i18n.New("这个文件已经不在播放")

// AudioDetails reads the tags and cover of fileID, which must be the file
// playing.
func (p *PlayerService) AudioDetails(fileID string) (AudioDetails, error) {
	return p.audioDetails(fileID, audiotags.Read)
}

func (p *PlayerService) audioDetails(fileID string, read func(context.Context, string) (audiotags.Tags, error)) (AudioDetails, error) {
	p.mu.Lock()
	url := p.current.URL
	if !p.started || !p.state.Running || url == "" || fileID == "" || p.fileID != fileID {
		p.mu.Unlock()
		return AudioDetails{}, errNotPlaying
	}
	m := p.audio
	if m == nil {
		ctx, cancel := context.WithTimeout(context.Background(), audioRead)
		m = &audioMemo{done: make(chan struct{}), cancel: cancel}
		p.audio = m
		p.mu.Unlock()

		tags, err := read(ctx, url)
		if err == nil {
			err = ctx.Err()
		}
		var d AudioDetails
		if err == nil {
			d = AudioDetails{FileID: fileID, Title: tags.Title, Artist: tags.Artist, Album: tags.Album, Date: tags.Date}
			if len(tags.Cover) > 0 {
				d.Cover = audioCoverURL(tags.CoverType, tags.Cover)
			}
		}
		p.mu.Lock()
		if p.audio == m {
			m.finish(d, err)
			if err != nil {
				p.audio = nil // Share this error with waiters, but let the page retry.
			}
		}
	} else if done := m.done; done != nil {
		p.mu.Unlock()
		<-done
		p.mu.Lock()
	}
	defer p.mu.Unlock()
	return m.details, m.err
}

func audioCoverURL(mediaType string, data []byte) string {
	var out strings.Builder
	out.Grow(len("data:;base64,") + len(mediaType) + base64.StdEncoding.EncodedLen(len(data)))
	out.WriteString("data:")
	out.WriteString(mediaType)
	out.WriteString(";base64,")
	// A multiple of three leaves padding to the final chunk only.
	var buf [4 * 1024]byte
	for chunk := range slices.Chunk(data, 3*1024) {
		out.Write(base64.StdEncoding.AppendEncode(buf[:0], chunk))
	}
	return out.String()
}
