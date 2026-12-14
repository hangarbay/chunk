package session

import (
	"github.com/hangarbay/chunk/internal/store"
	"context"
	"encoding/json"
	"errors"
	"io"
	"net"
	"net/http"
	"os"
	"strconv"
	"sync"
	"sync/atomic"
)

// Binding reports agent-bridge connection state to the host so it can render
// the footer connected indicator and mirror the writer pid.
type Binding struct {
	Bound     bool
	Writer    bool
	HolderPID int
	Harness   string
	Readers   int
}

// Controller is the live session the server drives. The TUI implements it;
// every mutating call runs in the same total order as user input.
type Controller interface {
	Context() (map[string]any, error)
	Export(includePatch, includeNotes bool) (map[string]any, error)
	Navigate(target NavigateTarget) error
	Reload(command ReloadCommand) error
	AddNote(handle NoteHandle, body, author string) (map[string]any, error)
	ApplyNotes(items json.RawMessage) error
	ListNotes(author, file string) ([]NoteView, error)
	RemoveNote(id string) error
	ClearNotes(file string, includeUser bool, confirm bool) (map[string]any, error)
	AddMark(mark MarkRange) (map[string]any, error)
	ClearMarks(file string) (map[string]any, error)
	PostChat(text, author string) error
	CurrentEpoch() int
	Row() store.SessionRow
	SetWriter(pid int)
}

type connCtxKey struct{}

// Server hosts one session's HTTP control API over its private unix socket.
type Server struct {
	ctrl      Controller
	listener  net.Listener
	server    *http.Server
	hub       *eventHub
	onBinding func(Binding)

	mu        sync.Mutex
	writer    int
	blocked   map[int]bool
	harnesses map[int]string
	connPIDs  map[string]map[int]bool
	pidConns  map[int]map[string]bool
	liveConns sync.Map
	nextConn  atomic.Uint64
}

// NewServer binds the session socket at the path recorded on the
// controller's row with mode 0600 and returns a server ready to Serve.
func NewServer(ctrl Controller, onBinding func(Binding)) (*Server, error) {
	row := ctrl.Row()
	if row.Socket == "" {
		return nil, newOpError(ErrUnwritable, "session row has no socket path")
	}
	if dir := dirOf(row.Socket); dir != "" {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
	}
	_ = os.Remove(row.Socket)
	listener, err := net.Listen("unix", row.Socket)
	if err != nil {
		return nil, err
	}
	if err := os.Chmod(row.Socket, 0o600); err != nil {
		_ = listener.Close()
		return nil, err
	}
	s := &Server{
		ctrl:      ctrl,
		listener:  listener,
		hub:       newEventHub(),
		blocked:   map[int]bool{},
		connPIDs:  map[string]map[int]bool{},
		pidConns:  map[int]map[string]bool{},
		harnesses: map[int]string{},
		onBinding: onBinding,
	}
	mux := http.NewServeMux()
	s.routes(mux)
	s.server = &http.Server{Handler: s.identify(mux), ConnState: s.connState, ConnContext: s.connContext}
	return s, nil
}

// Serve runs until the listener or Close stops it.
func (s *Server) Serve() error {
	err := s.server.Serve(s.listener)
	if errors.Is(err, http.ErrServerClosed) {
		return nil
	}
	return err
}

// Close stops the server and removes the socket file.
func (s *Server) Close() {
	_ = s.server.Close()
	if s.listener != nil {
		_ = s.listener.Close()
	}
	_ = os.Remove(s.ctrl.Row().Socket)
	s.hub.closeAll()
}

// Publish pushes an event to every open subscription stream.
func (s *Server) Publish(event Event) { s.hub.publish(event) }

func (s *Server) connContext(ctx context.Context, conn net.Conn) context.Context {
	id := strconv.FormatUint(s.nextConn.Add(1), 36)
	s.liveConns.Store(conn, id)
	return context.WithValue(ctx, connCtxKey{}, id)
}

func (s *Server) connState(conn net.Conn, state http.ConnState) {
	if state != http.StateClosed {
		return
	}
	if id, ok := s.liveConns.LoadAndDelete(conn); ok {
		s.releaseConn(id.(string))
	}
}

// identify wraps handlers so responses echo the request identifier.
func (s *Server) identify(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		next.ServeHTTP(&respWriter{ResponseWriter: w, requestID: r.Header.Get("X-Chunk-Request-Id")}, r)
	})
}

type respWriter struct {
	http.ResponseWriter
	requestID string
}

// Flush keeps the Flusher contract alive through the wrapper so the event
// stream can chunk its response.
func (w *respWriter) Flush() {
	if flusher, ok := w.ResponseWriter.(http.Flusher); ok {
		flusher.Flush()
	}
}

// --- routing ---

func (s *Server) routes(mux *http.ServeMux) {
	mux.HandleFunc("GET /v1/handshake", s.handleHandshake)
	mux.HandleFunc("GET /v1/session", s.handleSession)
	mux.HandleFunc("GET /v1/context", s.handleContext)
	mux.HandleFunc("GET /v1/export", s.handleExport)
	mux.HandleFunc("GET /v1/notes", s.handleListNotes)
	mux.HandleFunc("GET /v1/events", s.handleEvents)
	mux.HandleFunc("POST /v1/notes", s.guard(s.handleAddNote))
	mux.HandleFunc("POST /v1/notes/batch", s.guard(s.handleApplyNotes))
	mux.HandleFunc("POST /v1/notes/clear", s.guard(s.handleClearNotes))
	mux.HandleFunc("DELETE /v1/notes", s.guard(s.handleRemoveNote))
	mux.HandleFunc("POST /v1/navigate", s.guard(s.handleNavigate))
	mux.HandleFunc("POST /v1/reload", s.guard(s.handleReload))
	mux.HandleFunc("POST /v1/marks", s.guard(s.handleAddMark))
	mux.HandleFunc("DELETE /v1/marks", s.guard(s.handleClearMarks))
	mux.HandleFunc("POST /v1/chat", s.guard(s.handleChat))
	// Host-side control: the owning TUI or `chunk session disconnect` severs
	// a bridge directly, so no request round-trip through the store exists.
	mux.HandleFunc("POST /v1/revoke", s.handleRevoke)
}

func (s *Server) handleHandshake(w http.ResponseWriter, r *http.Request) {
	pid, _ := strconv.Atoi(r.URL.Query().Get("pid"))
	harness := r.URL.Query().Get("harness")
	if harness == "" {
		harness = "agent"
	}
	if build := r.URL.Query().Get("build"); build != "" && build != Build {
		s.reply(w, http.StatusConflict, Envelope{Error: ErrBuildMismatch, Detail: "session build " + Build + ", caller build " + build})
		return
	}
	s.mu.Lock()
	if pid > 0 && s.blocked[pid] {
		s.mu.Unlock()
		s.reply(w, http.StatusForbidden, Envelope{Error: ErrSessionHeld, Detail: "review revoked this bridge; connect it explicitly to resume"})
		return
	}
	if pid > 0 {
		s.noteConn(r, pid)
	}
	role, holder := "writer", 0
	switch {
	case s.writer == 0:
		s.writer = pid
	case s.writer != pid:
		role, holder = "reader", s.writer
	}
	if pid > 0 {
		s.harnesses[pid] = harness
	}
	s.mu.Unlock()
	if role == "writer" && pid > 0 {
		s.ctrl.SetWriter(pid)
	}
	// Every handshake, reader or writer, changes the connected picture the
	// footer renders, so publish the binding state unconditionally.
	s.notify()
	row := s.ctrl.Row()
	s.reply(w, http.StatusOK, Envelope{OK: true, Epoch: row.Epoch, HolderPID: holder,
		Data: HandshakeData{Build: Build, SessionID: row.ID, State: string(row.State), Epoch: row.Epoch, Role: role, HolderPID: holder}})
}

func (s *Server) handleSession(w http.ResponseWriter, _ *http.Request) {
	s.reply(w, http.StatusOK, Envelope{OK: true, Data: s.ctrl.Row()})
}

func (s *Server) handleContext(w http.ResponseWriter, _ *http.Request) {
	data, err := s.ctrl.Context()
	s.dispatch(w, data, err)
}

func (s *Server) handleExport(w http.ResponseWriter, r *http.Request) {
	q := r.URL.Query()
	data, err := s.ctrl.Export(q.Get("patch") == "1", q.Get("notes") == "1")
	s.dispatch(w, data, err)
}

func (s *Server) handleListNotes(w http.ResponseWriter, r *http.Request) {
	notes, err := s.ctrl.ListNotes(r.URL.Query().Get("author"), r.URL.Query().Get("file"))
	if err == nil && notes == nil {
		notes = []NoteView{}
	}
	s.dispatch(w, notes, err)
}

// guard enforces the build handshake, writer slot, and epoch on mutating
// requests before dispatch.
func (s *Server) guard(next func(http.ResponseWriter, *http.Request)) http.HandlerFunc {
	return func(w http.ResponseWriter, r *http.Request) {
		if build := r.Header.Get("X-Chunk-Build"); build != "" && build != Build {
			s.reply(w, http.StatusConflict, Envelope{Error: ErrBuildMismatch, Detail: "session build " + Build + ", caller build " + build})
			return
		}
		pid, _ := strconv.Atoi(r.Header.Get("X-Chunk-Pid"))
		s.mu.Lock()
		blocked := pid > 0 && s.blocked[pid]
		s.mu.Unlock()
		if blocked {
			s.reply(w, http.StatusForbidden, Envelope{Error: ErrSessionHeld, Detail: "review revoked this bridge; connect it explicitly to resume"})
			return
		}
		s.mu.Lock()
		if pid > 0 {
			s.noteConn(r, pid)
		}
		writer := s.writer
		s.mu.Unlock()
		if writer != 0 && pid != writer {
			s.reply(w, http.StatusLocked, Envelope{Error: ErrClaimHeld, Detail: "writer pid " + strconv.Itoa(writer), HolderPID: writer, Epoch: s.ctrl.CurrentEpoch()})
			return
		}
		if header := r.Header.Get("X-Chunk-Epoch"); header != "" {
			want, err := strconv.Atoi(header)
			current := s.ctrl.CurrentEpoch()
			if err == nil && want != current {
				s.reply(w, http.StatusConflict, Envelope{Error: ErrStaleEpoch, Detail: "session epoch " + strconv.Itoa(current), Epoch: current})
				return
			}
		}
		next(w, r)
	}
}

func (s *Server) handleAddNote(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Note   NoteHandle `json:"note"`
		Body   string     `json:"body"`
		Author string     `json:"author"`
	}
	if err := decodeBody(r, &body); err != nil {
		s.reply(w, http.StatusBadRequest, Envelope{Error: ErrInvalidAnchor, Detail: err.Error()})
		return
	}
	data, err := s.ctrl.AddNote(body.Note, body.Body, body.Author)
	s.dispatch(w, data, err)
}

func (s *Server) handleApplyNotes(w http.ResponseWriter, r *http.Request) {
	var raw json.RawMessage
	if err := decodeBody(r, &raw); err != nil {
		s.reply(w, http.StatusBadRequest, Envelope{Error: ErrInvalidAnchor, Detail: err.Error()})
		return
	}
	s.dispatch(w, nil, s.ctrl.ApplyNotes(raw))
}

func (s *Server) handleRemoveNote(w http.ResponseWriter, r *http.Request) {
	s.dispatch(w, nil, s.ctrl.RemoveNote(r.URL.Query().Get("id")))
}

func (s *Server) handleClearNotes(w http.ResponseWriter, r *http.Request) {
	var body struct {
		File        string `json:"file"`
		IncludeUser bool   `json:"include_user"`
		Confirm     bool   `json:"confirm"`
	}
	_ = decodeBody(r, &body)
	data, err := s.ctrl.ClearNotes(body.File, body.IncludeUser, body.Confirm)
	s.dispatch(w, data, err)
}

func (s *Server) handleNavigate(w http.ResponseWriter, r *http.Request) {
	var target NavigateTarget
	if err := decodeBody(r, &target); err != nil {
		s.reply(w, http.StatusBadRequest, Envelope{Error: ErrInvalidAnchor, Detail: err.Error()})
		return
	}
	s.dispatch(w, nil, s.ctrl.Navigate(target))
}

func (s *Server) handleReload(w http.ResponseWriter, r *http.Request) {
	var command ReloadCommand
	_ = decodeBody(r, &command)
	s.dispatch(w, nil, s.ctrl.Reload(command))
}

func (s *Server) handleAddMark(w http.ResponseWriter, r *http.Request) {
	var mark MarkRange
	if err := decodeBody(r, &mark); err != nil {
		s.reply(w, http.StatusBadRequest, Envelope{Error: ErrInvalidAnchor, Detail: err.Error()})
		return
	}
	data, err := s.ctrl.AddMark(mark)
	s.dispatch(w, data, err)
}

func (s *Server) handleClearMarks(w http.ResponseWriter, r *http.Request) {
	data, err := s.ctrl.ClearMarks(r.URL.Query().Get("file"))
	s.dispatch(w, data, err)
}

func (s *Server) handleChat(w http.ResponseWriter, r *http.Request) {
	var body struct {
		Text   string `json:"text"`
		Author string `json:"author"`
	}
	_ = decodeBody(r, &body)
	s.dispatch(w, nil, s.ctrl.PostChat(body.Text, body.Author))
}

func (s *Server) handleEvents(w http.ResponseWriter, r *http.Request) {
	if s.pidBlocked(r) {
		s.reply(w, http.StatusForbidden, Envelope{Error: ErrSessionHeld, Detail: "review revoked this bridge; connect it explicitly to resume"})
		return
	}
	flusher, ok := w.(http.Flusher)
	if !ok {
		s.reply(w, http.StatusNotImplemented, Envelope{Error: "internal", Detail: "streaming unsupported"})
		return
	}
	sub := s.hub.subscribe()
	defer s.hub.unsubscribe(sub)
	pid, _ := strconv.Atoi(r.Header.Get("X-Chunk-Pid"))
	if pid > 0 {
		s.mu.Lock()
		if s.blocked[pid] {
			s.mu.Unlock()
			s.reply(w, http.StatusForbidden, Envelope{Error: ErrSessionHeld, Detail: "review revoked this bridge; connect it explicitly to resume"})
			return
		}
		s.noteConn(r, pid)
		s.mu.Unlock()
	}
	w.Header().Set("Content-Type", "application/x-ndjson")
	w.WriteHeader(http.StatusOK)
	flusher.Flush()
	encoder := json.NewEncoder(w)
	for {
		select {
		case <-r.Context().Done():
			return
		case event, open := <-sub:
			if !open {
				return
			}
			// A revocation racing subscription setup still cuts the stream
			// at its very next event instead of leaking a live hold.
			if pid > 0 && s.pidBlocked(r) {
				return
			}
			if encoder.Encode(event) != nil {
				return
			}
			flusher.Flush()
		}
	}
}

// pidBlocked reports whether the session revoked the calling bridge, keyed
// by the pid carried on every control request.
func (s *Server) pidBlocked(r *http.Request) bool {
	pid, _ := strconv.Atoi(r.Header.Get("X-Chunk-Pid"))
	if pid <= 0 {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.blocked[pid]
}

// --- writer slot and liveness ---

// noteConn associates the calling connection with a bridge pid. The writer
// slot releases once the holder has no live connections left, because a
// closed socket proves the holder is gone.
func (s *Server) noteConn(r *http.Request, pid int) {
	id, _ := r.Context().Value(connCtxKey{}).(string)
	if id == "" || pid <= 0 {
		return
	}
	s.pidConns[pid] = orNew(s.pidConns[pid])
	s.pidConns[pid][id] = true
	if s.connPIDs[id] == nil {
		s.connPIDs[id] = map[int]bool{}
	}
	s.connPIDs[id][pid] = true
}

func (s *Server) releaseConn(id string) {
	s.mu.Lock()
	pids := s.connPIDs[id]
	delete(s.connPIDs, id)
	lost := false
	for pid := range pids {
		if set := s.pidConns[pid]; set != nil {
			delete(set, id)
			if len(set) == 0 {
				delete(s.pidConns, pid)
				delete(s.harnesses, pid)
				if pid == s.writer {
					lost = true
					s.writer = 0
				}
			}
		}
	}
	s.mu.Unlock()
	if lost {
		s.ctrl.SetWriter(0)
		s.hub.publish(Event{Kind: EventWriterReleased, Epoch: s.ctrl.CurrentEpoch()})
	}
	if lost || len(pids) > 0 {
		s.notify()
	}
}

func (s *Server) notify() {
	if s.onBinding == nil {
		return
	}
	s.mu.Lock()
	writer, readers := s.writer, 0
	harness := s.harnesses[writer]
	lowest := 0
	for pid := range s.pidConns {
		if pid != writer {
			readers++
			if lowest == 0 || pid < lowest {
				lowest = pid
			}
		}
	}
	bound := len(s.pidConns) > 0
	if !bound {
		harness = ""
	} else if harness == "" {
		harness = s.harnesses[lowest]
	}
	s.mu.Unlock()
	s.onBinding(Binding{Bound: bound, Writer: writer != 0, HolderPID: writer, Harness: harness, Readers: readers})
}

// handleRevoke severs one bridge at the host's request: the owning TUI and
// `chunk session disconnect` call this over the session socket, so a
// disconnect takes effect in one step instead of waiting on a store request.
func (s *Server) handleRevoke(w http.ResponseWriter, r *http.Request) {
	var body struct {
		PID int `json:"pid"`
	}
	if err := json.NewDecoder(r.Body).Decode(&body); err != nil || body.PID <= 0 {
		s.reply(w, http.StatusBadRequest, Envelope{Error: ErrInvalidAnchor, Detail: "pid is required"})
		return
	}
	s.Revoke(body.PID)
	s.reply(w, http.StatusOK, Envelope{OK: true, Epoch: s.ctrl.CurrentEpoch()})
}

// Revoke severs one bridge from the session without asking it first: its
// live connections close (releasing any writer slot it held), and later
// handshakes are refused with SessionHeld so it cannot re-claim the room it
// was cut from until Unblock names it again. This is how a disconnect and a
// same-harness supersede take effect; no store request is involved.
func (s *Server) Revoke(pid int) {
	if pid <= 0 {
		return
	}
	s.mu.Lock()
	s.blocked[pid] = true
	ids := make([]string, 0, len(s.pidConns[pid]))
	for id := range s.pidConns[pid] {
		ids = append(ids, id)
	}
	delete(s.pidConns, pid)
	delete(s.harnesses, pid)
	lost := pid == s.writer
	if lost {
		s.writer = 0
	}
	s.mu.Unlock()
	s.closeConns(ids)
	if lost {
		s.ctrl.SetWriter(0)
		s.hub.publish(Event{Kind: EventWriterReleased, Epoch: s.ctrl.CurrentEpoch()})
	}
	s.notify()
}

// Unblock lets a revoked bridge handshake again, used when the user
// explicitly connects it from the picker.
func (s *Server) Unblock(pid int) {
	if pid <= 0 {
		return
	}
	s.mu.Lock()
	delete(s.blocked, pid)
	s.mu.Unlock()
}

// closeConns force-closes every tracked connection in the set, so the
// revoked bridge's keep-alives and event stream end immediately instead of
// lingering as a phantom subscription.
func (s *Server) closeConns(ids []string) {
	if len(ids) == 0 {
		return
	}
	want := make(map[string]bool, len(ids))
	for _, id := range ids {
		want[id] = true
	}
	s.liveConns.Range(func(key, value any) bool {
		id, _ := value.(string)
		if !want[id] {
			return true
		}
		s.liveConns.Delete(key)
		if conn, ok := key.(net.Conn); ok {
			_ = conn.Close()
		}
		return true
	})
}

// --- response helpers ---

func (s *Server) dispatch(w http.ResponseWriter, data any, err error) {
	if err != nil {
		s.fromError(w, err)
		return
	}
	s.reply(w, http.StatusOK, Envelope{OK: true, Data: data, Epoch: s.ctrl.CurrentEpoch()})
}

func (s *Server) fromError(w http.ResponseWriter, err error) {
	if op, ok := AsOpError(err); ok {
		status := http.StatusBadRequest
		switch op.Kind {
		case ErrNotFound, ErrUnknownSession:
			status = http.StatusNotFound
		case ErrClaimHeld:
			status = http.StatusLocked
		case ErrStaleEpoch, ErrBuildMismatch, ErrBusy, ErrNotReloadable:
			status = http.StatusConflict
		}
		s.reply(w, status, Envelope{Error: op.Kind, Detail: op.Detail, Epoch: s.ctrl.CurrentEpoch()})
		return
	}
	s.reply(w, http.StatusInternalServerError, Envelope{Error: "internal", Detail: err.Error()})
}

func (s *Server) reply(w http.ResponseWriter, status int, body Envelope) {
	if rw, ok := w.(*respWriter); ok {
		body.RequestID = rw.requestID
	}
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(body)
}

func decodeBody(r *http.Request, target any) error {
	raw, err := io.ReadAll(io.LimitReader(r.Body, 1<<22))
	if err != nil {
		return err
	}
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, target)
}

func orNew(m map[string]bool) map[string]bool {
	if m == nil {
		return map[string]bool{}
	}
	return m
}

func dirOf(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' {
			return path[:i]
		}
	}
	return ""
}
