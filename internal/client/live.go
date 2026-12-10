package client

import (
	"bufio"
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"net/http"
	"strings"
	"sync/atomic"
	"time"
)

// LiveEvent is one event from the server's live stream: ready, reset, sync,
// change, backup or auth. It is an invalidation, never a record; see
// .design/09-api.md.
type LiveEvent struct {
	Name string
	// ID is the position a reconnect resumes after.
	ID   string
	Data []byte
}

// LiveStream reads one open live stream. It is not safe for concurrent use.
type LiveStream struct {
	url    string
	body   io.ReadCloser
	reader *bufio.Reader
	cancel context.CancelFunc
	idle   time.Duration
	timer  *time.Timer
	silent atomic.Bool
}

// maxLiveLine caps one line of a live stream; events are a few hundred bytes.
const maxLiveLine = 64 << 10

// ErrLiveSilent ends a stream that sent nothing, not even a heartbeat, for
// longer than its idle limit.
var ErrLiveSilent = errors.New("the live stream went silent")

// Live opens GET /api/v1/live. since is the ID of the last event a previous
// stream delivered, or "" to start with a reset. The answer's headers must
// arrive within the client's timeout; after that the stream lasts until the
// server ends it, ctx ends or nothing arrives for idle. The server sends a
// heartbeat at least every 20 seconds, so idle should be well above that.
func (c *Client) Live(ctx context.Context, since string, idle time.Duration) (*LiveStream, error) {
	ctx, cancel := context.WithCancel(ctx)
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, c.endpoint("/live", nil), nil)
	if err != nil {
		cancel()
		return nil, fmt.Errorf("build request: %w", err)
	}
	req.Header.Set("Accept", "text/event-stream")
	req.Header.Set("User-Agent", c.ua)
	if since != "" {
		req.Header.Set("Last-Event-ID", since)
	}
	c.credentials(req)
	// The usual client's timeout covers a whole answer; a stream's body does
	// not end, so only its headers are timed.
	streaming := &http.Client{Transport: c.http.Transport, CheckRedirect: c.http.CheckRedirect}
	headers := time.AfterFunc(c.timeout, cancel)
	resp, err := streaming.Do(req)
	if !headers.Stop() {
		// The timer cancelled the request, whether or not an answer raced it.
		if err == nil {
			resp.Body.Close()
		}
		err = fmt.Errorf("no answer within %s", c.timeout)
	}
	if err != nil {
		cancel()
		return nil, &NetError{URL: c.base.String(), Err: c.safeNetworkError(cleanURLError(err))}
	}
	if resp.StatusCode != http.StatusOK {
		e := decodeError(resp, io.LimitReader(resp.Body, 1<<20))
		e.URL = c.base.String()
		resp.Body.Close()
		cancel()
		return nil, c.safeServerError(e)
	}
	if ct := resp.Header.Get("Content-Type"); !strings.HasPrefix(ct, "text/event-stream") {
		resp.Body.Close()
		cancel()
		return nil, fmt.Errorf("server answered %q, not an event stream; is it a knowledgebase-server with live updates?", c.safeText(ct))
	}
	s := &LiveStream{
		url: c.base.String(), body: resp.Body, cancel: cancel, idle: idle,
		reader: bufio.NewReaderSize(resp.Body, maxLiveLine),
	}
	s.timer = time.AfterFunc(idle, func() {
		s.silent.Store(true)
		cancel()
	})
	return s, nil
}

// Next returns the next event, skipping heartbeats and the reconnection
// hint. It returns io.EOF when the server ends the stream, ErrLiveSilent
// when the stream went quiet and a NetError when the connection fails.
func (s *LiveStream) Next() (LiveEvent, error) {
	var ev LiveEvent
	var data [][]byte
	for {
		line, err := s.reader.ReadSlice('\n')
		if errors.Is(err, bufio.ErrBufferFull) {
			return LiveEvent{}, fmt.Errorf("a live stream line is longer than %d bytes", maxLiveLine)
		}
		if err != nil {
			switch {
			case s.silent.Load():
				return LiveEvent{}, ErrLiveSilent
			case errors.Is(err, io.EOF):
				return LiveEvent{}, io.EOF
			}
			return LiveEvent{}, &NetError{URL: s.url, Err: err}
		}
		s.timer.Reset(s.idle)
		line = bytes.TrimRight(line, "\r\n")
		if len(line) == 0 {
			if ev.Name == "" && data == nil {
				continue
			}
			if ev.Name == "" {
				ev.Name = "message"
			}
			ev.Data = bytes.Join(data, []byte("\n"))
			return ev, nil
		}
		if line[0] == ':' {
			continue
		}
		field, value, _ := bytes.Cut(line, []byte(":"))
		value = bytes.TrimPrefix(value, []byte(" "))
		switch string(field) {
		case "event":
			ev.Name = string(value)
		case "id":
			ev.ID = string(value)
		case "data":
			data = append(data, bytes.Clone(value))
		}
	}
}

// Close ends the stream.
func (s *LiveStream) Close() error {
	s.timer.Stop()
	s.cancel()
	return s.body.Close()
}
