package session

import (
	"bytes"
	"github.com/hangarbay/chunk/internal/store"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strconv"
	"sync/atomic"
)

// Client speaks the control API of one live session over its unix socket.
type Client struct {
	Socket  string
	PID     int
	Build   string
	Harness string

	http      *http.Client
	nextID    atomic.Uint64
	lastEpoch atomic.Int64
	baseCtx   context.Context
	baseKill  context.CancelFunc
}

// Epoch is the latest session epoch observed on any response.
func (c *Client) Epoch() int { return int(c.lastEpoch.Load()) }

// NewClient builds a client for a session socket. The transport dials the
// unix path on every request; keep-alives stay open so the server can tie
// the writer slot to live connections.
func NewClient(socket string, pid int) *Client {
	dialer := func(ctx context.Context, _, _ string) (net.Conn, error) {
		return (&net.Dialer{}).DialContext(ctx, "unix", socket)
	}
	baseCtx, baseKill := context.WithCancel(context.Background())
	return &Client{
		Socket:   socket,
		PID:      pid,
		Build:    Build,
		http:     &http.Client{Transport: &http.Transport{DialContext: dialer}},
		baseCtx:  baseCtx,
		baseKill: baseKill,
	}
}

// Handshake exchanges build identifiers and claims the writer slot when it
// is still free.
func (c *Client) Handshake(ctx context.Context) (HandshakeData, error) {
	var out HandshakeData
	req, err := c.request(ctx, http.MethodGet, "/v1/handshake?pid="+strconv.Itoa(c.PID)+
		"&build="+c.Build+"&harness="+url.QueryEscape(c.Harness), nil, 0)
	if err != nil {
		return out, err
	}
	_, err = c.do(req, &out)
	return out, err
}

func (c *Client) Session(ctx context.Context) (store.SessionRow, error) {
	var out store.SessionRow
	req, err := c.request(ctx, http.MethodGet, "/v1/session", nil, 0)
	if err != nil {
		return out, err
	}
	_, err = c.do(req, &out)
	return out, err
}

func (c *Client) Context(ctx context.Context) (map[string]any, error) {
	var out map[string]any
	req, err := c.request(ctx, http.MethodGet, "/v1/context", nil, 0)
	if err != nil {
		return nil, err
	}
	_, err = c.do(req, &out)
	return out, err
}

func (c *Client) Export(ctx context.Context, includePatch, includeNotes bool) (map[string]any, error) {
	var out map[string]any
	query := fmt.Sprintf("/v1/export?patch=%s&notes=%s", flagValue(includePatch), flagValue(includeNotes))
	req, err := c.request(ctx, http.MethodGet, query, nil, 0)
	if err != nil {
		return nil, err
	}
	_, err = c.do(req, &out)
	return out, err
}

func (c *Client) AddNote(ctx context.Context, handle NoteHandle, body, author string, epoch int) (map[string]any, error) {
	var out map[string]any
	payload := map[string]any{"note": handle, "body": body, "author": author}
	req, err := c.request(ctx, http.MethodPost, "/v1/notes", payload, epoch)
	if err != nil {
		return nil, err
	}
	_, err = c.do(req, &out)
	return out, err
}

func (c *Client) ApplyNotes(ctx context.Context, items json.RawMessage, epoch int) error {
	req, err := c.request(ctx, http.MethodPost, "/v1/notes/batch", items, epoch)
	if err != nil {
		return err
	}
	_, err = c.do(req, nil)
	return err
}

func (c *Client) ListNotes(ctx context.Context, author, file string) ([]NoteView, error) {
	var out []NoteView
	query := "/v1/notes?author=" + author + "&file=" + file
	req, err := c.request(ctx, http.MethodGet, query, nil, 0)
	if err != nil {
		return nil, err
	}
	_, err = c.do(req, &out)
	return out, err
}

func (c *Client) RemoveNote(ctx context.Context, id string, epoch int) error {
	req, err := c.request(ctx, http.MethodDelete, "/v1/notes?id="+id, nil, epoch)
	if err != nil {
		return err
	}
	_, err = c.do(req, nil)
	return err
}

func (c *Client) ClearNotes(ctx context.Context, file string, includeUser, confirm bool, epoch int) (map[string]any, error) {
	var out map[string]any
	payload := map[string]any{"file": file, "include_user": includeUser, "confirm": confirm}
	req, err := c.request(ctx, http.MethodPost, "/v1/notes/clear", payload, epoch)
	if err != nil {
		return nil, err
	}
	_, err = c.do(req, &out)
	return out, err
}

func (c *Client) Navigate(ctx context.Context, target NavigateTarget, epoch int) error {
	req, err := c.request(ctx, http.MethodPost, "/v1/navigate", target, epoch)
	if err != nil {
		return err
	}
	_, err = c.do(req, nil)
	return err
}

func (c *Client) Reload(ctx context.Context, command ReloadCommand, epoch int) error {
	req, err := c.request(ctx, http.MethodPost, "/v1/reload", command, epoch)
	if err != nil {
		return err
	}
	_, err = c.do(req, nil)
	return err
}

func (c *Client) AddMark(ctx context.Context, mark MarkRange, epoch int) (map[string]any, error) {
	var out map[string]any
	req, err := c.request(ctx, http.MethodPost, "/v1/marks", mark, epoch)
	if err != nil {
		return nil, err
	}
	_, err = c.do(req, &out)
	return out, err
}

func (c *Client) ClearMarks(ctx context.Context, file string, epoch int) (map[string]any, error) {
	var out map[string]any
	req, err := c.request(ctx, http.MethodDelete, "/v1/marks?file="+file, nil, epoch)
	if err != nil {
		return nil, err
	}
	_, err = c.do(req, &out)
	return out, err
}

func (c *Client) PostChat(ctx context.Context, text, author string, epoch int) error {
	payload := map[string]any{"text": text, "author": author}
	req, err := c.request(ctx, http.MethodPost, "/v1/chat", payload, epoch)
	if err != nil {
		return err
	}
	_, err = c.do(req, nil)
	return err
}

// Events opens the streaming subscription; the returned channel closes when
// the stream ends or ctx is cancelled.
func (c *Client) Events(ctx context.Context) (<-chan Event, error) {
	streamCtx, cancelStream := context.WithCancel(ctx)
	stop := context.AfterFunc(c.baseCtx, cancelStream)
	go func() {
		<-streamCtx.Done()
		stop()
	}()
	req, err := c.request(streamCtx, http.MethodGet, "/v1/events", nil, 0)
	if err != nil {
		return nil, err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	if resp.StatusCode != http.StatusOK {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 1<<12))
		_ = resp.Body.Close()
		return nil, fmt.Errorf("event stream: %s", string(body))
	}
	out := make(chan Event, 16)
	go func() {
		defer close(out)
		defer resp.Body.Close()
		decoder := json.NewDecoder(resp.Body)
		for {
			var event Event
			if err := decoder.Decode(&event); err != nil {
				return
			}
			select {
			case out <- event:
			case <-ctx.Done():
				return
			}
		}
	}()
	return out, nil
}

// Close ends the client's lease on the session: the event stream is
// cancelled first so its connection returns to the server, which releases
// the writer slot; then idle keep-alives are dropped. Cancelling only idle
// connections would leave a streaming subscription holding the session bound.
func (c *Client) Close() {
	c.baseKill()
	c.http.CloseIdleConnections()
}

// RevokeBridge asks the session to sever one bridge process outright: its
// connections close, any writer slot it held is released, and its later
// handshakes are refused until an explicit connect unblocks it.
func (c *Client) RevokeBridge(ctx context.Context, pid int) error {
	req, err := c.request(ctx, http.MethodPost, "/v1/revoke", map[string]any{"pid": pid}, 0)
	if err != nil {
		return err
	}
	_, err = c.do(req, nil)
	return err
}

func (c *Client) request(ctx context.Context, method, path string, payload any, epoch int) (*http.Request, error) {
	var body io.Reader
	if payload != nil {
		raw, err := json.Marshal(payload)
		if err != nil {
			return nil, err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, "http://session"+path, body)
	if err != nil {
		return nil, err
	}
	req.Header.Set("X-Chunk-Pid", strconv.Itoa(c.PID))
	req.Header.Set("X-Chunk-Build", c.Build)
	req.Header.Set("X-Chunk-Request-Id", strconv.FormatUint(c.nextID.Add(1), 36))
	if epoch >= 0 {
		req.Header.Set("X-Chunk-Epoch", strconv.Itoa(epoch))
	}
	if payload != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	return req, nil
}

func (c *Client) do(req *http.Request, out any) (*Envelope, error) {
	resp, err := c.http.Do(req)
	if err != nil {
		return nil, err
	}
	defer resp.Body.Close()
	raw, err := io.ReadAll(io.LimitReader(resp.Body, 1<<22))
	if err != nil {
		return nil, err
	}
	var env Envelope
	if err := json.Unmarshal(raw, &env); err != nil {
		return nil, fmt.Errorf("malformed envelope: %w", err)
	}
	if env.Epoch > 0 {
		c.lastEpoch.Store(int64(env.Epoch))
	}
	if resp.StatusCode >= 400 || env.Error != "" {
		return &env, &OpError{Kind: env.Error, Detail: env.Detail}
	}
	if out != nil && env.Data != nil {
		round, err := json.Marshal(env.Data)
		if err != nil {
			return &env, err
		}
		if err := json.Unmarshal(round, out); err != nil {
			return &env, err
		}
	}
	return &env, nil
}

func flagValue(v bool) string {
	if v {
		return "1"
	}
	return "0"
}
