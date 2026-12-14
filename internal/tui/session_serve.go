package tui

import (
	"github.com/hangarbay/chunk/internal/session"
	"github.com/hangarbay/chunk/internal/store"
	"encoding/json"
	"errors"
	"fmt"
	"log"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/google/uuid"
)

// controlMsg runs one session-control operation inside the update loop so
// remote frames and keystrokes form one total order.
// msgSender is the subset of a Bubble Tea program the control plane needs.
type msgSender interface {
	Send(msg tea.Msg)
}

type controlMsg struct {
	apply func(*reviewModel) (any, error)
	reply chan controlResult
}

type controlResult struct {
	data any
	err  error
}

// agentBindingMsg carries bridge bind/release state for the footer chip.
type agentBindingMsg session.Binding

const controlTimeout = 10 * time.Second

// sessionService implements session.Controller against the live review
// model, dispatching mutations through the Bubble Tea update loop.
type sessionService struct {
	sender atomic.Value // msgSender
	st     *store.Store
	log    *log.Logger

	mu      sync.Mutex
	row     store.SessionRow
	epoch   atomic.Int64
	stopped atomic.Bool
}

func (s *sessionService) logf(format string, args ...any) {
	if s.log != nil {
		s.log.Printf(format, args...)
	}
}

// openSessionLog appends TUI-side session control events to
// ~/.chunk/logs/tui-<pid>.log so bind/release problems are inspectable
// without grabbing the alternate screen.
func openSessionLog() *log.Logger {
	base, err := store.DefaultDir()
	if err != nil {
		return nil
	}
	dir := filepath.Join(base, "logs")
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return nil
	}
	file, err := os.OpenFile(filepath.Join(dir, fmt.Sprintf("tui-%d.log", os.Getpid())), os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0o600)
	if err != nil {
		return nil
	}
	return log.New(file, "chunk-tui ", log.LstdFlags)
}

func (s *sessionService) send(apply func(*reviewModel) (any, error)) (any, error) {
	loaded := s.sender.Load()
	program, ok := loaded.(msgSender)
	if !ok || program == nil || s.stopped.Load() {
		return nil, errors.New("session loop stopped")
	}
	message := controlMsg{apply: apply, reply: make(chan controlResult, 1)}
	go func() {
		defer func() {
			if recovered := recover(); recovered != nil {
				message.reply <- controlResult{err: errors.New("session loop closed")}
			}
		}()
		program.Send(message)
	}()
	select {
	case result := <-message.reply:
		return result.data, result.err
	case <-time.After(controlTimeout):
		return nil, errors.New("session operation timed out")
	}
}

// CurrentEpoch answers without touching the model loop.
func (s *sessionService) CurrentEpoch() int { return int(s.epoch.Load()) }

func (s *sessionService) Row() store.SessionRow {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.row
}

// SetWriter mirrors the in-memory slot onto the row; pid zero clears it.
func (s *sessionService) SetWriter(pid int) {
	s.mu.Lock()
	s.row.WriterPID = pid
	id := s.row.ID
	s.mu.Unlock()
	if pid > 0 {
		s.logf("writer slot granted pid=%d", pid)
	} else {
		s.logf("writer slot released")
	}
	if s.st != nil {
		if err := s.st.SetSessionWriter(id, pid); err != nil {
			s.logf("writer mirror failed: %v", err)
		}
	}
}

func (s *sessionService) setState(state store.State, epoch int) {
	s.epoch.Store(int64(epoch))
	s.mu.Lock()
	s.row.State = state
	s.row.Epoch = epoch
	id := s.row.ID
	s.mu.Unlock()
	if s.st != nil {
		_ = s.st.SetSessionState(id, string(state), epoch)
	}
}

// --- session.Controller reads ---

func (s *sessionService) Context() (map[string]any, error) {
	data, err := s.send(func(m *reviewModel) (any, error) {
		file := ""
		if index := fileIndexAtLine(m.files, m.scroll); index >= 0 && index < len(m.files) {
			file = m.files[index].path
		}
		notes := make([]string, 0, len(m.notes))
		for _, note := range m.notes {
			if note.replyTo == "" {
				notes = append(notes, note.id)
			}
		}
		return map[string]any{
			"file":         file,
			"scroll":       m.scroll,
			"line_count":   len(m.lines),
			"file_count":   len(m.files),
			"note_count":   len(notes),
			"focused_note": m.selectedNote,
			"epoch":        m.epoch,
			"width":        m.width,
		}, nil
	})
	if err != nil {
		return nil, err
	}
	return data.(map[string]any), nil
}

func (s *sessionService) Export(includePatch, includeNotes bool) (map[string]any, error) {
	data, err := s.send(func(m *reviewModel) (any, error) {
		files := make([]map[string]any, 0, len(m.files))
		for _, file := range m.files {
			hunks := 0
			for index := file.start; index < file.end && index < len(m.lines); index++ {
				if strings.HasPrefix(m.lines[index], "@@") {
					hunks++
				}
			}
			files = append(files, map[string]any{
				"path": file.path, "additions": file.additions,
				"deletions": file.deletions, "hunks": hunks,
			})
		}
		out := map[string]any{"files": files, "title": m.storeDiff}
		if includePatch {
			out["patch"] = m.patch
		}
		if includeNotes {
			out["notes"] = m.noteViews("", "")
		}
		return out, nil
	})
	if err != nil {
		return nil, err
	}
	return data.(map[string]any), nil
}

func (s *sessionService) ListNotes(author, file string) ([]session.NoteView, error) {
	data, err := s.send(func(m *reviewModel) (any, error) {
		return m.noteViews(author, file), nil
	})
	if err != nil {
		return nil, err
	}
	return data.([]session.NoteView), nil
}

// --- session.Controller mutations ---

func (s *sessionService) AddNote(handle session.NoteHandle, body, author string) (map[string]any, error) {
	data, err := s.send(func(m *reviewModel) (any, error) {
		note, ok := m.noteForHandle(handle, body, author)
		if !ok {
			return nil, session.NewOpError(session.ErrInvalidAnchor, "anchor %s:%s %d-%d is outside the changeset", handle.File, handle.Side, handle.Start, handle.End)
		}
		if handle.ReplyTo != "" && !m.hasNote(handle.ReplyTo) {
			return nil, session.NewOpError(session.ErrInvalidAnchor, "reply target %s is unknown", handle.ReplyTo)
		}
		note.replyTo = handle.ReplyTo
		m.notes = append(m.notes, note)
		m.persistNotes(note)
		m.emitNote(session.EventNoteChanged, note, "added")
		return map[string]any{"note_id": note.id, "epoch": m.epoch}, nil
	})
	if err != nil {
		return nil, err
	}
	return data.(map[string]any), nil
}

func (s *sessionService) ApplyNotes(items json.RawMessage) error {
	var batch []struct {
		Note   session.NoteHandle `json:"note"`
		Body   string             `json:"body"`
		Author string             `json:"author"`
	}
	if err := json.Unmarshal(items, &batch); err != nil || len(batch) == 0 {
		return session.NewOpError(session.ErrInvalidAnchor, "batch must be a non-empty JSON array")
	}
	_, err := s.send(func(m *reviewModel) (any, error) {
		// Validate every anchor against the current state, assigning unique
		// ids against the working list, before changing anything.
		working := append([]reviewNote{}, m.notes...)
		notes := make([]reviewNote, 0, len(batch))
		for _, item := range batch {
			note, ok := m.noteForHandle(item.Note, item.Body, item.Author)
			if !ok {
				return nil, session.NewOpError(session.ErrInvalidAnchor, "batch rejected atomically: anchor %s %d-%d", item.Note.File, item.Note.Start, item.Note.End)
			}
			if item.Note.ReplyTo != "" {
				resolvable := false
				for _, candidate := range working {
					if candidate.id == item.Note.ReplyTo {
						resolvable = true
					}
				}
				if !resolvable {
					return nil, session.NewOpError(session.ErrInvalidAnchor, "batch reply target %s is unknown", item.Note.ReplyTo)
				}
				note.replyTo = item.Note.ReplyTo
			}
			note.id = nextNoteID(working)
			working = append(working, note)
			notes = append(notes, note)
		}
		for _, note := range notes {
			m.notes = append(m.notes, note)
		}
		m.persistNotes(notes...)
		for _, note := range notes {
			m.emitNote(session.EventNoteChanged, note, "added")
		}
		return nil, nil
	})
	return err
}

func (s *sessionService) RemoveNote(id string) error {
	_, err := s.send(func(m *reviewModel) (any, error) {
		if !m.hasNote(id) {
			return nil, session.NewOpError(session.ErrNotFound, "note %s is absent", id)
		}
		var removed []string
		kept := make([]reviewNote, 0, len(m.notes))
		var gone reviewNote
		for _, note := range m.notes {
			if note.id == id || note.replyTo == id {
				removed = append(removed, note.id)
				if note.id == id {
					gone = note
				}
				continue
			}
			kept = append(kept, note)
		}
		m.notes = kept
		m.forgetNotes(removed)
		if m.selectedNote == id {
			m.selectedNote = ""
		}
		m.emitNote(session.EventNoteChanged, gone, "removed")
		return nil, nil
	})
	return err
}

func (s *sessionService) ClearNotes(file string, includeUser, confirm bool) (map[string]any, error) {
	data, err := s.send(func(m *reviewModel) (any, error) {
		if !confirm {
			return map[string]any{"confirmation_required": true}, nil
		}
		var removed []string
		var removedNotes []reviewNote
		kept := make([]reviewNote, 0, len(m.notes))
		for _, note := range m.notes {
			match := file == "" || note.filePath == file
			human := note.author == "" || note.author == "user"
			if match && (includeUser || !human) {
				removed = append(removed, note.id)
				removedNotes = append(removedNotes, note)
				continue
			}
			kept = append(kept, note)
		}
		droppedParents := true
		for droppedParents {
			droppedParents = false
			alive := map[string]bool{}
			for _, note := range kept {
				alive[note.id] = true
			}
			next := kept[:0:0]
			for _, note := range kept {
				if note.replyTo != "" && !alive[note.replyTo] {
					removed = append(removed, note.id)
					removedNotes = append(removedNotes, note)
					droppedParents = true
					continue
				}
				next = append(next, note)
			}
			kept = next
		}
		m.notes = kept
		m.forgetNotes(removed)
		m.selectedNote = ""
		for _, note := range removedNotes {
			m.emitNote(session.EventNoteChanged, note, "removed")
		}
		return map[string]any{"removed": len(removed)}, nil
	})
	if err != nil {
		return nil, err
	}
	return data.(map[string]any), nil
}

func (s *sessionService) Navigate(target session.NavigateTarget) error {
	_, err := s.send(func(m *reviewModel) (any, error) {
		return nil, m.navigate(target)
	})
	return err
}

func (s *sessionService) Reload(command session.ReloadCommand) error {
	_, err := s.send(func(m *reviewModel) (any, error) {
		empty := command.Verb == "" && command.Ref == "" && command.Pathspec == "" && command.Source == ""
		if !empty {
			if m.reloadFor == nil {
				return nil, session.NewOpError(session.ErrNotReloadable, "this review source supports refresh only")
			}
			loader, err := m.reloadFor(command)
			if err != nil {
				return nil, session.NewOpError(session.ErrNotReloadable, "%v", err)
			}
			m.reload = loader
		}
		if m.reload == nil {
			return nil, session.NewOpError(session.ErrNotReloadable, "the patch came from standard input")
		}
		m.refresh()
		s.setState(store.StateActive, m.epoch)
		return nil, nil
	})
	return err
}

func (s *sessionService) AddMark(mark session.MarkRange) (map[string]any, error) {
	data, err := s.send(func(m *reviewModel) (any, error) {
		if mark.Start < 0 || mark.End < mark.Start {
			return nil, session.NewOpError(session.ErrInvalidAnchor, "mark range %d-%d is not ordered", mark.Start, mark.End)
		}
		known := false
		for _, file := range m.files {
			if file.path == mark.File {
				known = true
			}
		}
		if !known || mark.Line < 1 {
			return nil, session.NewOpError(session.ErrInvalidAnchor, "mark target %s line %d is unknown", mark.File, mark.Line)
		}
		id := "mark-" + strconv.Itoa(len(m.marks)+1)
		m.marks = append(m.marks, reviewMark{id: id, file: mark.File, side: mark.Side, line: mark.Line, start: mark.Start, end: mark.End, tone: mark.Tone})
		m.emit(session.EventMarkChanged, id, mark.File)
		return map[string]any{"mark_id": id}, nil
	})
	if err != nil {
		return nil, err
	}
	return data.(map[string]any), nil
}

func (s *sessionService) ClearMarks(file string) (map[string]any, error) {
	data, err := s.send(func(m *reviewModel) (any, error) {
		kept := m.marks[:0:0]
		removed := 0
		for _, mark := range m.marks {
			if file == "" || mark.file == file {
				removed++
				continue
			}
			kept = append(kept, mark)
		}
		m.marks = kept
		if removed > 0 {
			m.emit(session.EventMarkChanged, "", file)
		}
		return map[string]any{"removed": removed}, nil
	})
	if err != nil {
		return nil, err
	}
	return data.(map[string]any), nil
}

func (s *sessionService) PostChat(text, author string) error {
	_, err := s.send(func(m *reviewModel) (any, error) {
		if strings.TrimSpace(text) == "" {
			return nil, session.NewOpError(session.ErrInvalidAnchor, "chat text is empty")
		}
		if author == "" {
			author = "agent"
		}
		m.notice = "chat " + author + ": " + text
		return nil, nil
	})
	return err
}

// --- model-side helpers ---

func (m *reviewModel) hasNote(id string) bool {
	for _, note := range m.notes {
		if note.id == id {
			return true
		}
	}
	return false
}

// noteForHandle resolves a control-plane anchor into a reviewNote using the
// same rendered-line mapping the interactive composer relies on.
func (m *reviewModel) noteForHandle(handle session.NoteHandle, body, author string) (reviewNote, bool) {
	if body == "" || handle.File == "" {
		return reviewNote{}, false
	}
	if handle.Side == "" {
		handle.Side = "new"
	}
	if handle.Start < 1 {
		return reviewNote{}, false
	}
	if handle.End == 0 {
		handle.End = handle.Start
	}
	if handle.End < handle.Start {
		return reviewNote{}, false
	}
	side := store.SideNew
	if handle.Side == "old" {
		side = store.SideOld
	}
	row := store.NoteRow{
		ID: nextNoteID(m.notes), RepoRoot: m.storeRepo, DiffKey: m.storeDiff,
		Author: author, Classification: store.ClassLocal,
		FilePath: handle.File, Side: side,
		StartLine: handle.Start, EndLine: handle.End,
		Body: body, CreatedAt: nowStamp(),
	}
	return m.noteFromRow(row)
}

func (m *reviewModel) noteViews(author, file string) []session.NoteView {
	out := make([]session.NoteView, 0, len(m.notes))
	for _, note := range m.notes {
		if author != "" && note.author != author {
			continue
		}
		if file != "" && note.filePath != file {
			continue
		}
		side := "new"
		start, end := note.newStart, note.newEnd
		if start < 1 {
			side, start, end = "old", note.oldStart, note.oldEnd
		}
		out = append(out, session.NoteView{
			ID: note.id, File: note.filePath, Side: side,
			Start: start, EndLine: end, Body: note.body,
			Author: note.author, ReplyTo: note.replyTo,
			Classification: "Local", CreatedAt: note.createdAt,
		})
	}
	return out
}

func (m *reviewModel) navigate(target session.NavigateTarget) error {
	if target.Relative != "" {
		delta, err := parseRelative(target.Relative)
		if err != nil {
			return session.NewOpError(session.ErrInvalidAnchor, "relative target %q", target.Relative)
		}
		m.scroll = clamp(m.scroll+delta, 0, max(0, len(m.lines)-1))
		m.viewTop = m.scroll
		m.updateCurrentFile()
		m.emit(session.EventFocusChanged, "", "")
		return nil
	}
	if target.Note != "" {
		needle := strings.ToLower(target.Note)
		for _, note := range m.notes {
			if strings.Contains(strings.ToLower(note.body), needle) {
				m.selectedNote = note.id
				m.scroll = max(0, note.start-1)
				m.viewTop = m.scroll
				m.emit(session.EventFocusChanged, note.id, note.filePath)
				return nil
			}
		}
		return session.NewOpError(session.ErrNotFound, "no note matches %q", target.Note)
	}
	if target.File == "" {
		return session.NewOpError(session.ErrInvalidAnchor, "absolute targets require a file")
	}
	if target.Hunk == 0 && target.OldLine == 0 && target.NewLine == 0 {
		return session.NewOpError(session.ErrInvalidAnchor, "file needs one of hunk, old_line, or new_line")
	}
	file, ok := m.fileByPath(target.File)
	if !ok {
		return session.NewOpError(session.ErrNotFound, "file %s is not in the changeset", target.File)
	}
	limit := min(file.end, len(m.lines))
	if target.Hunk > 0 {
		hunk := 0
		for index := file.start; index < limit; index++ {
			if !strings.HasPrefix(m.lines[index], "@@") {
				continue
			}
			hunk++
			if hunk == target.Hunk {
				m.scroll = index
				m.viewTop = m.scroll
				m.updateCurrentFile()
				m.emit(session.EventFocusChanged, "", file.path)
				return nil
			}
		}
		return session.NewOpError(session.ErrNotFound, "file %s has %d hunks", file.path, hunk)
	}
	wantNew := target.NewLine > 0
	number := target.NewLine
	if !wantNew {
		number = target.OldLine
	}
	for index := file.start; index < limit && index < len(m.lineNumbers); index++ {
		numbers := m.lineNumbers[index]
		got := numbers.new
		if !wantNew {
			got = numbers.old
		}
		if got == number {
			m.scroll = index
			m.viewTop = m.scroll
			m.updateCurrentFile()
			m.emit(session.EventFocusChanged, "", file.path)
			return nil
		}
	}
	return session.NewOpError(session.ErrNotFound, "line %d is outside %s", number, file.path)
}

func (m *reviewModel) fileByPath(path string) (reviewFile, bool) {
	suffix := strings.TrimPrefix(path, "/")
	for _, file := range m.files {
		if file.path == path || strings.HasSuffix(file.path, "/"+suffix) || strings.HasSuffix(path, "/"+file.path) {
			return file, true
		}
	}
	return reviewFile{}, false
}

func parseRelative(text string) (int, error) {
	switch text {
	case "top":
		return -1 << 30, nil
	case "bottom":
		return 1 << 30, nil
	}
	if !strings.HasPrefix(text, "+") && !strings.HasPrefix(text, "-") {
		return 0, errors.New("relative targets are +n or -n")
	}
	return strconv.Atoi(text)
}

func clamp(value, low, high int) int {
	return max(low, min(value, high))
}

// emit hands a review event to the session server without blocking the loop.
func (m reviewModel) emit(kind, noteID, file string) {
	if m.eventSink == nil {
		return
	}
	m.eventSink(session.Event{Kind: kind, NoteID: noteID, File: file, Epoch: m.epoch})
}

// emitNote carries the note body and the change action so the bridge can
// wake an agent on new commentary only, without a second read.
func (m reviewModel) emitNote(kind string, note reviewNote, action string) {
	if m.eventSink == nil {
		return
	}
	side := "new"
	start, end := note.newStart, note.newEnd
	if start < 1 {
		side, start, end = "old", note.oldStart, note.oldEnd
	}
	author := note.author
	if author == "" {
		author = "user"
	}
	m.eventSink(session.Event{Kind: kind, NoteID: note.id, File: note.filePath, Epoch: m.epoch,
		Data: map[string]string{
			"action": action,
			"author": author, "body": note.body, "side": side,
			"start_line": strconv.Itoa(start), "end_line": strconv.Itoa(end),
			"reply_to": note.replyTo, "created_at": note.createdAt,
		}})
}

// dropStaleMarks removes marks whose file content changed in the reload.
func (m *reviewModel) dropStaleMarks(oldDigests map[string]string) {
	if len(m.marks) == 0 {
		return
	}
	fresh := fileDigests(m.lines, m.files)
	kept := m.marks[:0:0]
	for _, mark := range m.marks {
		if digest, ok := fresh[mark.file]; ok && digest == oldDigests[mark.file] {
			kept = append(kept, mark)
		}
	}
	m.marks = kept
}

func fileDigests(lines []string, files []reviewFile) map[string]string {
	out := make(map[string]string, len(files))
	for _, file := range files {
		start, end := clamp(file.start, 0, len(lines)), clamp(file.end, 0, len(lines)+1)
		out[file.path] = strings.Join(lines[start:end], "\n")
	}
	return out
}

// marksForLine returns the agent marks covering one rendered row. Mark
// offsets count runes of the diff line content, after the row prefix.
func (m reviewModel) marksForLine(index int) []reviewMark {
	if len(m.marks) == 0 || index >= len(m.lineNumbers) {
		return nil
	}
	fileIndex := fileIndexAtLine(m.files, index)
	if fileIndex < 0 || fileIndex >= len(m.files) {
		return nil
	}
	file := m.files[fileIndex]
	numbers := m.lineNumbers[index]
	var out []reviewMark
	for _, mark := range m.marks {
		if mark.file != file.path {
			continue
		}
		want := numbers.new
		if mark.side == "old" {
			want = numbers.old
		}
		if want == mark.line {
			out = append(out, mark)
		}
	}
	return out
}

// startSessionControl inserts the Opening session row, then binds the
// per-session unix socket server. The row commits before Serve accepts any
// frame. On any failure the review simply runs without control transport.
func startSessionControl(st *store.Store, target ReviewTarget) (*sessionService, *session.Server) {
	runDir, err := store.RunDir()
	if err != nil {
		return nil, nil
	}
	if err := os.MkdirAll(runDir, 0o700); err != nil {
		return nil, nil
	}
	sessionPath := target.SessionPath
	if sessionPath == "" {
		sessionPath = target.RepoRoot
	}
	id := uuid.NewString()
	service := &sessionService{st: st, log: openSessionLog(), row: store.SessionRow{
		ID: id, RepoRoot: target.RepoRoot, SessionPath: sessionPath,
		PID: os.Getpid(), Socket: filepath.Join(runDir, id+".sock"),
		Build: session.Build, State: store.StateOpening, StartedAt: nowStamp(),
	}}
	if err := st.UpsertSession(service.row); err != nil {
		service.logf("session row insert failed repo=%q socket=%q: %v", target.RepoRoot, service.row.Socket, err)
		return nil, nil
	}
	service.logf("session open id=%s repo=%q path=%q socket=%s", id, target.RepoRoot, sessionPath, service.row.Socket)
	binding := func(update session.Binding) {
		if loaded := service.sender.Load(); loaded != nil {
			if program, ok := loaded.(msgSender); ok {
				program.Send(agentBindingMsg(update))
			}
		}
	}
	srv, err := session.NewServer(service, binding)
	if err != nil {
		service.logf("session socket bind failed at %s: %v", service.row.Socket, err)
		_ = st.DeleteSession(id)
		return nil, nil
	}
	return service, srv
}

// shutdown deletes the session row, clears bridge bindings and leftover
// connect requests that named this session, and removes the socket at clean
// exit so no listing shows a bridge connected to a closed review.
func (s *sessionService) shutdown(srv *session.Server) {
	s.stopped.Store(true)
	if srv != nil {
		srv.Close()
	}
	if s.st != nil {
		id := s.Row().ID
		if err := s.st.ClearBridgeBindings(id); err != nil {
			s.logf("clear bridge bindings failed: %v", err)
		}
		if err := s.st.DeleteBindRequestsForSession(id); err != nil {
			s.logf("clear bind requests failed: %v", err)
		}
		if err := s.st.DeleteLegacyUnbindRequests(id); err != nil {
			s.logf("clear legacy unbind requests failed: %v", err)
		}
		_ = s.st.DeleteSession(id)
	}
	s.logf("session closed id=%s", s.Row().ID)
}

// paintMarkedLine splices visual-only rune-offset mark ranges into the
// plain rendered row before the row style applies. Mark tones map onto
// semantic palette roles; ranges that fall outside the content are skipped.
func (m reviewModel) paintMarkedLine(index int, base, line string, useLineNumber bool) string {
	marks := m.marksForLine(index)
	if len(marks) == 0 {
		return base
	}
	content := line
	if useLineNumber {
		content = line[1:]
	}
	offset := len(base) - len(content)
	if offset < 0 {
		return base
	}
	p := m.pal()
	type span struct {
		from, to int
		bg       string
	}
	var spans []span
	for _, mark := range marks {
		from, okFrom := runeToByte(content, mark.start)
		to, okTo := runeToByte(content, mark.end)
		if !okFrom || !okTo || to <= from {
			continue
		}
		spans = append(spans, span{from, to, toneEscape(mark.tone, p)})
	}
	if len(spans) == 0 {
		return base
	}
	sort.Slice(spans, func(i, j int) bool { return spans[i].from < spans[j].from })
	var out strings.Builder
	cursor := 0
	for _, s := range spans {
		if s.from < cursor {
			continue
		}
		out.WriteString(content[cursor:s.from])
		out.WriteString(s.bg)
		out.WriteString(content[s.from:s.to])
		out.WriteString("\x1b[49m")
		cursor = s.to
	}
	out.WriteString(content[cursor:])
	return base[:offset] + out.String()
}

func runeToByte(s string, runeOffset int) (int, bool) {
	if runeOffset < 0 {
		return 0, false
	}
	count := 0
	for byteIndex := range s {
		if count == runeOffset {
			return byteIndex, true
		}
		count++
	}
	return len(s), runeOffset == count
}

func toneEscape(tone string, p palette) string {
	var color lipgloss.Color
	switch tone {
	case "match":
		color = p.selected
	case "info":
		color = p.noted
	case "warning":
		color = p.hover
	case "error":
		color = p.delBg
	default:
		color = p.metaBg
	}
	hex := strings.TrimPrefix(string(color), "#")
	if len(hex) != 6 {
		return "\x1b[48;5;238m"
	}
	value, err := strconv.ParseUint(hex, 16, 32)
	if err != nil {
		return "\x1b[48;5;238m"
	}
	return fmt.Sprintf("\x1b[48;2;%d;%d;%dm", byte(value>>16), byte(value>>8), byte(value))
}
