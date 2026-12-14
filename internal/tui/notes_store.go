package tui

import (
	"fmt"
	"strconv"
	"strings"
	"time"

	"github.com/hangarbay/chunk/internal/session"
	"github.com/hangarbay/chunk/internal/store"
)

func nowStamp() string {
	return time.Now().UTC().Format(time.RFC3339)
}

// ReviewTarget names the review whose notes persist together.
type ReviewTarget struct {
	RepoRoot    string
	DiffKey     string
	SessionPath string
	// ReloadFor builds a replacement loader for a control-plane reload.
	ReloadFor func(session.ReloadCommand) (func() ([]byte, error), error)
}

func (m *reviewModel) attachNotes(st *store.Store, repoRoot, diffKey string) {
	if st == nil || repoRoot == "" || diffKey == "" {
		return
	}
	m.store, m.storeRepo, m.storeDiff = st, repoRoot, diffKey
	rows, err := st.FetchNotes(repoRoot, diffKey, nil, nil)
	if err != nil {
		return
	}
	parents := make(map[string]reviewNote, len(rows))
	var replies []reviewNote
	for _, row := range rows {
		note, ok := m.noteFromRow(row)
		if !ok {
			continue
		}
		if note.replyTo == "" {
			parents[note.id] = note
		} else {
			replies = append(replies, note)
		}
	}
	for _, reply := range replies {
		if _, ok := parents[reply.replyTo]; ok {
			parents[reply.id] = reply
		}
	}
	var notes []reviewNote
	for _, row := range rows {
		if note, ok := parents[row.ID]; ok {
			notes = append(notes, note)
		}
	}
	m.notes = notes
}

func (m reviewModel) noteFromRow(row store.NoteRow) (reviewNote, bool) {
	if row.StartLine < 1 || row.EndLine < row.StartLine {
		return reviewNote{}, false
	}
	wantNew := row.Side != store.SideOld
	start, end := -1, -1
	var oldStart, oldEnd, newStart, newEnd int
	for _, file := range m.files {
		if file.path != row.FilePath {
			continue
		}
		for i := file.start; i < file.end && i < len(m.lineNumbers); i++ {
			numbers := m.lineNumbers[i]
			line := numbers.new
			if !wantNew {
				line = numbers.old
			}
			if line < row.StartLine || line > row.EndLine {
				continue
			}
			if start < 0 {
				start = i
			}
			end = i
			if numbers.old > 0 {
				if oldStart == 0 || numbers.old < oldStart {
					oldStart = numbers.old
				}
				oldEnd = max(oldEnd, numbers.old)
			}
			if numbers.new > 0 {
				if newStart == 0 || numbers.new < newStart {
					newStart = numbers.new
				}
				newEnd = max(newEnd, numbers.new)
			}
		}
	}
	if start < 0 {
		return reviewNote{}, false
	}
	return reviewNote{
		id: row.ID, filePath: row.FilePath,
		start: start, end: end,
		oldStart: oldStart, oldEnd: oldEnd,
		newStart: newStart, newEnd: newEnd,
		body: row.Body, author: row.Author, replyTo: row.ReplyTo, createdAt: row.CreatedAt,
	}, true
}

func (m reviewModel) noteRow(n reviewNote) store.NoteRow {
	side, start, end := store.SideNew, n.newStart, n.newEnd
	if start < 1 {
		side, start, end = store.SideOld, n.oldStart, n.oldEnd
	}
	author := n.author
	if author == "" {
		author = "user"
	}
	return store.NoteRow{
		ID: n.id, RepoRoot: m.storeRepo, DiffKey: m.storeDiff,
		Author: author, Classification: store.ClassLocal,
		FilePath: n.filePath, Side: side, StartLine: start, EndLine: end,
		Body: n.body, ReplyTo: n.replyTo, CreatedAt: n.createdAt,
	}
}

func (m *reviewModel) persistNotes(notes ...reviewNote) {
	if m.store == nil || len(notes) == 0 {
		return
	}
	rows := make([]store.NoteRow, 0, len(notes))
	for _, n := range notes {
		rows = append(rows, m.noteRow(n))
	}
	if err := m.store.WriteNoteBatch(rows); err != nil {
		m.notice = "notes not saved: " + err.Error()
	}
}

func (m *reviewModel) forgetNotes(ids []string) {
	if m.store == nil || len(ids) == 0 {
		return
	}
	if err := m.store.DeleteNotes(ids); err != nil {
		m.notice = "notes not updated: " + err.Error()
	}
}

func nextNoteID(notes []reviewNote) string {
	highest := 0
	for _, n := range notes {
		if rest, ok := strings.CutPrefix(n.id, "note-"); ok {
			if v, err := strconv.Atoi(rest); err == nil && v > highest {
				highest = v
			}
		}
	}
	return fmt.Sprintf("note-%d", highest+1)
}
