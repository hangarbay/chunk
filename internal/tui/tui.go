package tui

import (
	"fmt"
	"github.com/hangarbay/chunk/internal/session"
	"github.com/hangarbay/chunk/internal/store"
	"strconv"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/charmbracelet/x/ansi"
)

type reviewModel struct {
	patch               string
	notes               []reviewNote
	noteDraft           string
	selectionStart      int
	selectionEnd        int
	selectionActive     bool
	selectedNote        string
	threadFocused       bool
	hoveredRow          int
	composerActive      bool
	threadActionsActive bool
	threadAction        int
	editingNoteID       string
	replyParent         string
	reload              func() ([]byte, error)
	notice              string
	lines               []string
	lineNumbers         []diffLineNumbers
	files               []reviewFile
	currentFile         int
	scroll              int
	noDiff              bool
	lineNumber          bool
	showPrefs           bool
	preferenceSelection int
	theme               string
	preview             string
	showThemePicker     bool
	themePick           int
	width               int
	height              int
	viewTop             int
	motion              *motionRun
	motionOn            bool
	persist             func(key, value string) error
	store               *store.Store
	storeRepo           string
	storeDiff           string
	plainCache          *string
	author              string
	epoch               int
	marks               []reviewMark
	eventSink           func(event session.Event)
	reloadFor           func(command session.ReloadCommand) (func() ([]byte, error), error)
	agentBound          bool
	agentWriter         bool
	agentHarness        string
	agentReaders        int
	noticeToken         int
	noticeLink          bool
	pendingNotice       tea.Cmd
	sessionID           string
	connectAgent        bool
	bridges             []store.BridgeRow
	bridgePick          int
	pinnedBridge        string
	pendingBind         string
	revokeBridge        func(pid int)
	unblockBridge       func(pid int)
	sessionRepo         string
	autoConnect         bool
	autoRefresh         bool
	disconnected        map[int]bool
	pairTries           map[string]int
	watchBusy           bool
	watchToken          int
	watchErr            string
	liveEvery           time.Duration
	eventLog            func(format string, args ...any)
	epochSync           func(epoch int)
}

type reviewMark struct {
	id    string
	file  string
	side  string
	line  int
	start int
	end   int
	tone  string
}

type reviewNote struct {
	id        string
	filePath  string
	start     int
	end       int
	oldStart  int
	oldEnd    int
	newStart  int
	newEnd    int
	body      string
	author    string
	replyTo   string
	createdAt string
}

type reviewFile struct {
	path      string
	start     int
	end       int
	additions int
	deletions int
}

type diffLineNumbers struct {
	old int
	new int
}

func newReviewModel(patch []byte, noDiff bool) reviewModel {
	text := strings.TrimSuffix(string(patch), "\n")
	var lines []string
	if text != "" {
		lines = strings.Split(text, "\n")
	}
	model := reviewModel{patch: string(patch), lines: lines, files: parseReviewFiles(lines), noDiff: noDiff, lineNumber: true, lineNumbers: parseLineNumbers(lines), hoveredRow: -1, theme: DefaultTheme}
	rendered := ""
	model.plainCache = &rendered
	return model
}

// pal resolves the styles of the live preview, or of the applied theme when
// nothing is being previewed.
func (m reviewModel) pal() palette {
	name := m.theme
	if m.preview != "" {
		name = m.preview
	}
	return paletteFor(themeByName(name))
}

func parseReviewFiles(lines []string) []reviewFile {
	var files []reviewFile
	for index, line := range lines {
		if strings.HasPrefix(line, "diff --git ") {
			if len(files) > 0 {
				files[len(files)-1].end = index
			}
			fields := strings.Fields(line)
			path := line
			if len(fields) >= 4 {
				path = strings.TrimPrefix(fields[3], "b/")
			}
			files = append(files, reviewFile{path: path, start: index})
			continue
		}
		if strings.HasPrefix(line, "diff --git") || strings.HasPrefix(line, "index ") || strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ") {
			continue
		}
		if len(files) == 0 {
			continue
		}
		if strings.HasPrefix(line, "+") {
			files[len(files)-1].additions++
		} else if strings.HasPrefix(line, "-") {
			files[len(files)-1].deletions++
		}
	}
	if len(files) > 0 {
		files[len(files)-1].end = len(lines)
	}
	return files
}

func parseLineNumbers(lines []string) []diffLineNumbers {
	lineNumbers := make([]diffLineNumbers, len(lines))
	var oldLine, newLine int
	for index, line := range lines {
		if strings.HasPrefix(line, "@@") {
			oldLine, newLine = parseHunkLineNumbers(line)
			continue
		}
		if len(line) == 0 {
			continue
		}
		switch line[0] {
		case ' ':
			lineNumbers[index] = diffLineNumbers{old: oldLine, new: newLine}
			oldLine++
			newLine++
		case '-':
			if !strings.HasPrefix(line, "---") {
				lineNumbers[index] = diffLineNumbers{old: oldLine}
				oldLine++
			}
		case '+':
			if !strings.HasPrefix(line, "+++") {
				lineNumbers[index] = diffLineNumbers{new: newLine}
				newLine++
			}
		}
	}
	return lineNumbers
}

func parseHunkLineNumbers(header string) (int, int) {
	var oldStart, newStart int
	if _, err := fmt.Sscanf(header, "@@ -%d", &oldStart); err != nil {
		return 0, 0
	}
	separator := strings.Index(header, " +")
	if separator < 0 {
		return 0, 0
	}
	if _, err := fmt.Sscanf(header[separator+1:], "+%d", &newStart); err != nil {
		return 0, 0
	}
	return oldStart, newStart
}

func (m reviewModel) Init() tea.Cmd {
	return m.liveTickCmd()
}

func (m reviewModel) Update(message tea.Msg) (tea.Model, tea.Cmd) {
	if control, ok := message.(controlMsg); ok {
		data, err := control.apply(&m)
		control.reply <- controlResult{data: data, err: err}
		return m, nil
	}
	if binding, ok := message.(agentBindingMsg); ok {
		wasBound := m.agentBound
		m.agentBound = binding.Bound
		m.agentWriter = binding.Bound && binding.Writer
		m.agentHarness = binding.Harness
		m.agentReaders = binding.Readers
		if m.agentBound {
			m.pendingBind = ""
		}
		if !m.agentBound {
			m.agentHarness = ""
			m.agentReaders = 0
		} else if m.noticeIsLinkPending() {
			// the live chip replaces the pending-request notice
			m.notice = ""
		}
		if m.agentBound {
			// one live connection per harness: the newest bridge wins
			m.supersedeSameHarness()
		}
		if !wasBound && m.agentBound {
			m.startMotion(motionTriggerAgentConnected)
			return m, m.motionTickCmd()
		}
		return m, nil
	}
	if expire, ok := message.(noticeExpireMsg); ok {
		if expire.token == m.noticeToken {
			m.notice = ""
		}
		return m, nil
	}
	if key, ok := message.(tea.KeyMsg); ok && m.composerActive {
		return m.updateComposer(key)
	}
	if key, ok := message.(tea.KeyMsg); ok && m.threadActionsActive {
		return m.updateThreadActions(key)
	}
	switch message := message.(type) {
	case liveTickMsg:
		return m, m.updateLiveTick()
	case liveReadMsg:
		return m, m.updateLiveRead(message)
	case motionFrameMsg:
		return m.updateMotion(message)
	case tea.KeyMsg:
		if m.connectAgent {
			return m, m.updateConnectAgent(message)
		}
		m.notice = ""
		if m.showThemePicker {
			switch message.String() {
			case "q", "ctrl+c":
				return m, tea.Quit
			case "esc":
				reverted := m.preview != "" && m.preview != m.theme
				m.showThemePicker = false
				m.preview = ""
				if reverted {
					m.startMotion(motionTriggerThemeChanged)
				}
			case "up", "k":
				m.moveThemePick(-1)
				m.startMotion(motionTriggerThemeChanged)
			case "down", "j":
				m.moveThemePick(1)
				m.startMotion(motionTriggerThemeChanged)
			case "enter", " ":
				names := ThemeNames()
				next := m.theme
				if m.preview != "" {
					next = m.preview
				} else {
					next = names[m.themePick]
				}
				changed := next != m.theme
				m.preview = ""
				m.theme = next
				m.showThemePicker = false
				if changed {
					m.savePref(prefTheme, next)
					m.startMotion(motionTriggerThemeChanged)
				}
			}
			return m, m.motionTickCmd()
		}
		if m.showPrefs {
			switch message.String() {
			case "q", "ctrl+c":
				return m, tea.Quit
			case "esc", "/":
				m.preview = ""
				m.showPrefs = false
			case "up", "k":
				m.preferenceSelection = max(0, m.preferenceSelection-1)
			case "down", "j":
				m.preferenceSelection = min(5, m.preferenceSelection+1)
			case "enter", " ":
				m.togglePreference(m.preferenceSelection)
			}
			return m, nil
		}
		switch message.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		case "/":
			m.showPrefs = true
		case "a":
			m.openConnectAgent()
		case "l":
			m.lineNumber = !m.lineNumber
			m.savePref(prefLineNumbers, strconv.FormatBool(m.lineNumber))
		case "c":
			start, end := m.selectionStart, m.selectionEnd
			if !m.selectionActive {
				start = m.currentDiffRow()
				end = start
			}
			if start > end {
				start, end = end, start
			}
			if start >= 0 && lineSelectionHasDiff(m.lines, start, end) {
				m.selectionStart = start
				m.selectionEnd = end
				m.selectionActive = true
				m.composerActive = true
				m.noteDraft = ""
				m.replyParent = ""
			}
		case "enter":
			if m.selectionActive && lineSelectionHasDiff(m.lines, m.selectionStart, m.selectionEnd) {
				m.noteDraft = ""
				m.replyParent = ""
				m.composerActive = true
			} else if m.selectedNote != "" {
				m.openThreadActions()
			}
		case "shift+up", "shift+k":
			if m.selectionActive {
				m.selectionEnd = m.clampedSelectionEnd(m.selectionEnd, max(0, m.selectionEnd-1))
			}
		case "shift+down", "shift+j":
			if m.selectionActive {
				m.selectionEnd = m.clampedSelectionEnd(m.selectionEnd, min(len(m.lines)-1, m.selectionEnd+1))
			}
		case "esc", "escape":
			m.selectionActive = false
			m.selectedNote = ""
			m.threadFocused = false
			m.threadActionsActive = false
		case "r":
			if note := m.focusedNote(); m.threadFocused && note != nil {
				m.replyParent = note.id
				m.noteDraft = ""
				m.composerActive = true
			} else {
				m.refresh()
				if m.notice == "" {
					m.startMotion(motionTriggerReloadApplied)
				}
				return m, m.motionTickCmd()
			}
		case "d", "delete":
			m.deleteFocusedNote()
		case "up", "k":
			m.scrollBy(-1)
		case "down", "j":
			m.scrollBy(1)
		case "pgup":
			m.scrollBy(-m.pageSize())
		case "pgdown", " ":
			m.scrollBy(m.pageSize())
		case "home", "g":
			m.scroll = 0
			m.viewTop = 0
		case "end", "G":
			m.scroll = m.maxScroll()
			m.viewTop = m.scroll
		}
	case tea.MouseMsg:
		if m.showPrefs || m.composerActive {
			return m, nil
		}
		if m.threadActionsActive {
			m.handleThreadActionsMouse(message)
			return m, nil
		}
		switch message.Button {
		case tea.MouseButtonWheelUp:
			m.scrollBy(-3)
		case tea.MouseButtonWheelDown:
			m.scrollBy(3)
		case tea.MouseButtonNone:
			if message.Action == tea.MouseActionMotion {
				m.hoveredRow = m.hoverableDiffRow(message.Y)
			}
		case tea.MouseButtonLeft:
			switch message.Action {
			case tea.MouseActionMotion:
				m.hoveredRow = m.hoverableDiffRow(message.Y)
				if row := m.renderedRowAtMouseY(message.Y, 1); m.selectionActive && row >= 0 {
					m.selectionEnd = m.clampedSelectionEnd(m.selectionEnd, row)
				}
			case tea.MouseActionPress:
				if row := m.selectableDiffRow(message.Y); row >= 0 {
					if id := noteIDAtLine(m.notes, row); id != "" {
						m.selectedNote = id
						m.selectionActive = false
						m.openThreadActions()
						break
					}
					m.selectedNote = ""
					m.threadFocused = false
					m.selectionStart = row
					m.selectionEnd = row
					m.selectionActive = true
					break
				}
				if id := m.noteThreadAtMouseY(message.Y); id != "" {
					m.selectedNote = id
					m.selectionActive = false
					m.openThreadActions()
				}
			case tea.MouseActionRelease:
				if !m.selectionActive {
					break
				}
				if row := m.renderedRowAtMouseY(message.Y, 1); row >= 0 {
					m.selectionEnd = row
				}
				if m.selectionStart != m.selectionEnd && lineSelectionHasDiff(m.lines, min(m.selectionStart, m.selectionEnd), max(m.selectionStart, m.selectionEnd)) {
					m.composerActive = true
					m.noteDraft = ""
					m.replyParent = ""
				} else {
					m.selectionActive = false
					m.selectedNote = ""
					m.threadFocused = false
				}
			}
		}
	case tea.WindowSizeMsg:
		m.width = message.Width
		m.height = message.Height
		m.clampScroll()
	}
	m.viewTop = m.scroll
	m.updateCurrentFile()
	return m, nil
}

func noteIDAtLine(notes []reviewNote, line int) string {
	for _, note := range notes {
		if note.replyTo == "" && line >= note.start && line <= note.end {
			return note.id
		}
	}
	return ""
}

func noteCoversLine(notes []reviewNote, line int) bool {
	return noteIDAtLine(notes, line) != ""
}

func (m reviewModel) clampedSelectionEnd(current, target int) int {
	if target == current {
		return current
	}
	step := 1
	if target < current {
		step = -1
	}
	for pos := current + step; pos >= 0 && pos < len(m.lines); pos += step {
		if noteCoversLine(m.notes, pos) {
			return pos - step
		}
		if pos == target {
			return target
		}
	}
	return target
}

func (m reviewModel) selectableDiffRow(mouseY int) int {
	row := m.renderedRowAtMouseY(mouseY, 1)
	if row < 0 || row >= len(m.lines) || !isDiffContentLine(m.lines[row]) {
		return -1
	}
	return row
}

func (m reviewModel) hoverableDiffRow(mouseY int) int {
	row := m.selectableDiffRow(mouseY)
	if row >= 0 && noteCoversLine(m.notes, row) {
		return -1
	}
	return row
}

func (m reviewModel) renderedRowAtMouseY(mouseY, viewportTop int) int {
	if mouseY < viewportTop {
		return -1
	}
	targetRow := mouseY - viewportTop
	renderedRow := 0
	for index := m.scroll; index < len(m.lines) && renderedRow < m.pageSize(); index++ {
		line := m.lines[index]
		if isPatchPreamble(line) {
			if strings.HasPrefix(line, "diff --git ") && fileHeaderAt(m.lines, index) != "" {
				if renderedRow == targetRow {
					return -1
				}
				renderedRow++
			}
			continue
		}
		if renderedRow == targetRow {
			return index
		}
		renderedRow++
		for _, note := range m.notes {
			if note.replyTo == "" && note.end == index {
				renderedRow++
				for _, reply := range m.notes {
					if reply.replyTo == note.id {
						renderedRow++
					}
				}
			}
		}
	}
	return -1
}

func (m reviewModel) currentDiffRow() int {
	for index := m.scroll; index < len(m.lines); index++ {
		if isDiffContentLine(m.lines[index]) && !noteCoversLine(m.notes, index) {
			return index
		}
	}
	return -1
}

func (m reviewModel) updateComposer(key tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch key.Type {
	case tea.KeyEsc:
		m.composerActive = false
		m.replyParent = ""
		m.editingNoteID = ""
		m.noteDraft = ""
		m.selectionActive = false
	case tea.KeyCtrlS:
		if m.editingNoteID != "" {
			m.applyNoteEdit()
		} else if strings.TrimSpace(m.noteDraft) != "" {
			m.saveNote()
		}
		m.composerActive = false
		m.replyParent = ""
		m.editingNoteID = ""
	case tea.KeyEnter:
		m.noteDraft += "\n"
	case tea.KeyBackspace, tea.KeyDelete:
		if m.noteDraft != "" {
			_, size := lastRune(m.noteDraft)
			m.noteDraft = m.noteDraft[:len(m.noteDraft)-size]
		}
	case tea.KeyRunes:
		m.noteDraft += string(key.Runes)
	case tea.KeySpace:
		m.noteDraft += " "
	}
	return m, nil
}

func (m *reviewModel) saveNote() {
	if m.replyParent != "" {
		for _, parent := range m.notes {
			if parent.id == m.replyParent {
				note := reviewNote{id: nextNoteID(m.notes), filePath: parent.filePath, start: parent.start, end: parent.end, oldStart: parent.oldStart, oldEnd: parent.oldEnd, newStart: parent.newStart, newEnd: parent.newEnd, body: strings.TrimSpace(m.noteDraft), author: m.author, replyTo: parent.id, createdAt: nowStamp()}
				m.notes = append(m.notes, note)
				m.persistNotes(note)
				m.emitNote(session.EventNoteChanged, note, "added")
				m.selectionActive = false
				m.selectedNote = parent.id
				return
			}
		}
		return
	}
	start, end := orderedRange(m.selectionStart, m.selectionEnd)
	if start < 0 || end >= len(m.lines) || !lineSelectionHasDiff(m.lines, start, end) || len(m.files) == 0 {
		return
	}
	file := m.files[fileIndexAtLine(m.files, start)]
	oldStart, oldEnd, newStart, newEnd := selectionLineRanges(m.lineNumbers, start, end)
	id := nextNoteID(m.notes)
	note := reviewNote{id: id, filePath: file.path, start: start, end: end, oldStart: oldStart, oldEnd: oldEnd, newStart: newStart, newEnd: newEnd, body: strings.TrimSpace(m.noteDraft), author: m.author, createdAt: nowStamp()}
	m.notes = append(m.notes, note)
	m.persistNotes(note)
	m.emitNote(session.EventNoteChanged, note, "added")
	m.selectionActive = false
	m.selectedNote = id
}

func (m *reviewModel) deleteFocusedNote() {
	if !m.threadFocused {
		return
	}
	note := m.focusedNote()
	if note == nil {
		return
	}
	id := note.id
	kept := make([]reviewNote, 0, len(m.notes))
	var removed []string
	for _, candidate := range m.notes {
		if candidate.id == id || candidate.replyTo == id {
			removed = append(removed, candidate.id)
			continue
		}
		kept = append(kept, candidate)
	}
	m.notes = kept
	m.forgetNotes(removed)
	m.emitNote(session.EventNoteChanged, *note, "removed")
	m.selectedNote = ""
	m.threadFocused = false
}

func (m *reviewModel) applyNoteEdit() {
	body := strings.TrimSpace(m.noteDraft)
	if body == "" {
		return
	}
	for index := range m.notes {
		if m.notes[index].id == m.editingNoteID {
			m.notes[index].body = body
			m.persistNotes(m.notes[index])
			m.emitNote(session.EventNoteChanged, m.notes[index], "edited")
			return
		}
	}
}

func (m *reviewModel) openThreadActions() {
	m.threadFocused = true
	m.threadActionsActive = true
	m.threadAction = 0
}

func (m reviewModel) updateThreadActions(key tea.KeyMsg) (tea.Model, tea.Cmd) {
	switch key.String() {
	case "esc", "q", "ctrl+c":
		m.threadActionsActive = false
		m.threadFocused = false
		m.selectedNote = ""
	case "up", "k":
		m.threadAction = max(0, m.threadAction-1)
	case "down", "j":
		m.threadAction = min(2, m.threadAction+1)
	case "enter", " ":
		m.runThreadAction()
	case "e":
		m.threadAction = 0
		m.runThreadAction()
	case "r":
		m.threadAction = 1
		m.runThreadAction()
	case "d":
		m.threadAction = 2
		m.runThreadAction()
	}
	return m, nil
}

func (m *reviewModel) runThreadAction() {
	note := m.selectedNoteAtScroll()
	if note == nil {
		m.threadActionsActive = false
		return
	}
	switch m.threadAction {
	case 0:
		m.editingNoteID = note.id
		m.noteDraft = note.body
		m.replyParent = ""
		m.composerActive = true
		m.threadActionsActive = false
	case 1:
		m.replyParent = note.id
		m.noteDraft = ""
		m.composerActive = true
		m.threadActionsActive = false
	case 2:
		m.deleteFocusedNote()
		m.threadActionsActive = false
	}
}

func (m *reviewModel) handleThreadActionsMouse(message tea.MouseMsg) {
	switch message.Button {
	case tea.MouseButtonWheelUp:
		m.scrollBy(-3)
	case tea.MouseButtonWheelDown:
		m.scrollBy(3)
	case tea.MouseButtonLeft:
		if message.Action != tea.MouseActionPress {
			return
		}
		if index, ok := m.threadActionRowAt(message.Y, message.X); ok {
			m.threadAction = index
			m.runThreadAction()
			return
		}
		m.threadActionsActive = false
		m.threadFocused = false
		m.selectedNote = ""
	}
}

func (m reviewModel) threadActionRowAt(mouseY, mouseX int) (int, bool) {
	if m.height < 3 {
		return 0, false
	}
	modal := m.threadActionsView()
	modalRows := strings.Split(modal, "\n")
	top := 1
	band := m.height - 2
	if band > len(modalRows) {
		top += (band - len(modalRows)) / 2
	}
	index := mouseY - (top + 4)
	if index < 0 || index > 2 {
		return 0, false
	}
	modalWidth := lipgloss.Width(modal)
	left := (m.width - modalWidth) / 2
	if left < 0 {
		left = 0
	}
	if mouseX <= left || mouseX > left+modalWidth {
		return 0, false
	}
	return index, true
}

func (m reviewModel) focusedNote() *reviewNote {
	for index := range m.notes {
		if m.notes[index].id == m.selectedNote && m.notes[index].replyTo == "" {
			return &m.notes[index]
		}
	}
	return nil
}

func (m *reviewModel) refresh() {
	if m.reload == nil {
		m.notice = "Refresh unavailable: the patch came from standard input"
		return
	}
	patch, err := m.reload()
	if err != nil {
		m.notice = fmt.Sprintf("Refresh failed: %v", err)
		return
	}
	// An explicit reload makes any in-flight automatic source read obsolete.
	m.watchToken++
	m.watchErr = ""
	m.applyPatch(patch)
}

// applyPatch installs a freshly read changeset, dropping annotations whose
// anchors no longer exist and bumping the epoch for subscribers.
func (m *reviewModel) applyPatch(patch []byte) {
	oldDigests := fileDigests(m.lines, m.files)
	text := strings.TrimSuffix(string(patch), "\n")
	var lines []string
	if text != "" {
		lines = strings.Split(text, "\n")
	}
	m.patch = string(patch)
	m.lines = lines
	m.files = parseReviewFiles(lines)
	m.lineNumbers = parseLineNumbers(lines)
	dropped := m.notes
	m.notes = compatibleNotes(m.files, lines, m.notes)
	m.dropStaleMarks(oldDigests)
	var removed []string
	for _, old := range dropped {
		survives := false
		for _, keep := range m.notes {
			if keep.id == old.id {
				survives = true
				break
			}
		}
		if !survives {
			removed = append(removed, old.id)
		}
	}
	m.forgetNotes(removed)
	m.selectionActive = false
	m.hoveredRow = -1
	if m.focusedNote() == nil {
		m.selectedNote = ""
		m.threadFocused = false
	}
	m.clampScroll()
	m.viewTop = m.scroll
	m.updateCurrentFile()
	m.epoch++
	if m.epochSync != nil {
		// The session row and the epoch guard track reloads, not just the view.
		m.epochSync(m.epoch)
	}
	m.emit(session.EventContentReloaded, "", "")
}

func compatibleNotes(files []reviewFile, lines []string, notes []reviewNote) []reviewNote {
	alive := make(map[string]bool, len(notes))
	kept := make([]reviewNote, 0, len(notes))
	for _, note := range notes {
		if note.replyTo == "" && noteAnchorValid(files, lines, note) {
			alive[note.id] = true
			kept = append(kept, note)
		}
	}
	for _, note := range notes {
		if note.replyTo != "" && alive[note.replyTo] {
			kept = append(kept, note)
		}
	}
	return kept
}

func noteAnchorValid(files []reviewFile, lines []string, note reviewNote) bool {
	if note.start < 0 || note.end < note.start || note.end >= len(lines) {
		return false
	}
	anchored := false
	for _, file := range files {
		if file.path == note.filePath && note.start >= file.start && note.end < file.end {
			anchored = true
			break
		}
	}
	return anchored && lineSelectionHasDiff(lines, note.start, note.end)
}

func (m reviewModel) selectedNoteAtScroll() *reviewNote {
	if m.selectedNote != "" {
		for index := range m.notes {
			if m.notes[index].id == m.selectedNote && m.notes[index].replyTo == "" {
				return &m.notes[index]
			}
		}
	}
	for index := range m.notes {
		if m.notes[index].replyTo == "" && m.notes[index].start <= m.scroll && m.scroll <= m.notes[index].end {
			return &m.notes[index]
		}
	}
	return nil
}

func orderedRange(start, end int) (int, int) {
	return min(start, end), max(start, end)
}

func lineSelectionHasDiff(lines []string, start, end int) bool {
	for index := start; index <= end && index < len(lines); index++ {
		if isDiffContentLine(lines[index]) {
			return true
		}
	}
	return false
}

func selectionLineRanges(numbers []diffLineNumbers, start, end int) (int, int, int, int) {
	oldStart, oldEnd, newStart, newEnd := 0, 0, 0, 0
	for index := start; index <= end && index < len(numbers); index++ {
		line := numbers[index]
		if line.old > 0 {
			if oldStart == 0 {
				oldStart = line.old
			}
			oldEnd = line.old
		}
		if line.new > 0 {
			if newStart == 0 {
				newStart = line.new
			}
			newEnd = line.new
		}
	}
	return oldStart, oldEnd, newStart, newEnd
}

func lastRune(value string) (rune, int) {
	for index := len(value) - 1; index >= 0; index-- {
		if value[index]&0xc0 != 0x80 {
			return []rune(value[index:])[0], len(value) - index
		}
	}
	return 0, 0
}

func (m *reviewModel) updateCurrentFile() {
	if len(m.files) == 0 {
		return
	}
	m.currentFile = fileIndexAtLine(m.files, m.viewTop)
}

func fileIndexAtLine(files []reviewFile, line int) int {
	for index, file := range files {
		if line >= file.start && line < file.end {
			return index
		}
		if line < file.start && index > 0 {
			return index - 1
		}
	}
	return len(files) - 1
}

func (m *reviewModel) togglePreference(index int) {
	switch index {
	case 0:
		m.lineNumber = !m.lineNumber
		m.savePref(prefLineNumbers, strconv.FormatBool(m.lineNumber))
	case 1:
		m.noDiff = !m.noDiff
		m.savePref(prefNoDiff, strconv.FormatBool(m.noDiff))
	case 2:
		m.showThemePicker = true
		m.themePick = themeIndex(m.theme)
		m.preview = ThemeNames()[m.themePick]
	case 3:
		m.motionOn = !m.motionOn
		if !m.motionOn {
			m.motion = nil
		}
		m.savePref(prefMotion, strconv.FormatBool(m.motionOn))
	case 4:
		m.autoConnect = !m.autoConnect
		m.savePref(prefAutoConnect, strconv.FormatBool(m.autoConnect))
	case 5:
		m.autoRefresh = !m.autoRefresh
		if !m.autoRefresh {
			m.watchBusy = false
			m.watchErr = ""
		}
		m.savePref(prefAutoRefresh, strconv.FormatBool(m.autoRefresh))
	}
}

// moveThemePick steps the picker cursor and previews that theme live; the
// preview applies only on Enter and reverts when the picker closes.
func (m *reviewModel) moveThemePick(delta int) {
	names := ThemeNames()
	m.themePick = (m.themePick + delta + len(names)) % len(names)
	m.preview = names[m.themePick]
}

func (m *reviewModel) scrollBy(delta int) {
	m.scroll += delta
	m.clampScroll()
	m.viewTop = m.scroll
}

func (m *reviewModel) clampScroll() {
	if m.scroll < 0 {
		m.scroll = 0
	}
	if m.scroll > m.maxScroll() {
		m.scroll = m.maxScroll()
	}
}

func (m reviewModel) pageSize() int {
	if m.height == 0 {
		return len(m.lines)
	}
	pageSize := m.height - 2
	if pageSize < 1 {
		return 1
	}
	return pageSize
}

func (m reviewModel) maxScroll() int {
	if m.noDiff {
		return 0
	}
	visibleLines := m.pageSize()
	rendered := 0
	for index := len(m.lines) - 1; index >= 0; index-- {
		rendered += m.renderedRowsForLine(index)
		if rendered >= visibleLines {
			return index
		}
	}
	return 0
}

func (m reviewModel) renderedRowsForLine(index int) int {
	line := m.lines[index]
	if isPatchPreamble(line) {
		if strings.HasPrefix(line, "diff --git ") && fileHeaderAt(m.lines, index) != "" {
			return 1
		}
		return 0
	}
	rows := 1
	for _, note := range m.notes {
		if note.replyTo == "" && note.end == index {
			rows++
			for _, reply := range m.notes {
				if reply.replyTo == note.id {
					rows++
				}
			}
		}
	}
	return rows
}

func (m reviewModel) View() string {
	view := m.composeView()
	if m.plainCache != nil {
		*m.plainCache = view
	}
	return paintMotion(view, m.motion, time.Now())
}

func (m reviewModel) composeView() string {
	if m.width < 1 {
		m.width = 80
	}
	base := m.reviewView()
	if m.composerActive {
		return m.overlayModal(base, m.commentComposerView())
	}
	if m.connectAgent {
		return m.overlayModal(base, m.connectAgentsView())
	}
	if m.threadActionsActive {
		return m.overlayModal(base, m.threadActionsView())
	}
	if m.showPrefs {
		base = m.overlayModal(base, m.preferencesView())
		if m.showThemePicker {
			base = m.overlayModal(base, m.themePickerView())
		}
		return base
	}
	return base
}

func (m reviewModel) themePickerView() string {
	width := min(max(m.width-8, 36), 60)
	p := m.pal()
	rows := []string{p.pill.Render("Themes")}
	for index, name := range ThemeNames() {
		text := preferenceMarker(index == m.themePick) + " " + name
		if name == m.theme {
			gap := max(1, (width-4)-lipgloss.Width(text)-len("current"))
			text += strings.Repeat(" ", gap) + "current"
		}
		style := p.meta.Width(width - 4).MaxWidth(width - 4).MaxHeight(1)
		if index == m.themePick {
			style = style.Foreground(p.headerFg).Background(p.selected).Bold(true)
		}
		rows = append(rows, style.Render(text))
	}
	rows = append(rows, p.footer.Width(width-4).Render("↑/↓ preview · enter apply · esc cancel"))
	panel := lipgloss.NewStyle().Width(width).Padding(1, 2).Border(lipgloss.RoundedBorder()).BorderForeground(p.accent).Background(p.PanelBg)
	return panel.Render(lipgloss.JoinVertical(lipgloss.Left, rows...))
}

func (m reviewModel) commentComposerView() string {
	width := min(max(m.width-8, 36), 70)
	title := "Add comment"
	if m.replyParent != "" {
		title = "Reply"
	}
	if m.editingNoteID != "" {
		title = "Edit comment"
	}
	selection := ""
	if m.replyParent == "" && m.selectionStart >= 0 && m.selectionStart < len(m.lines) {
		start, end := orderedRange(m.selectionStart, m.selectionEnd)
		selection = fmt.Sprintf("Selected lines %d-%d", start+1, end+1)
	}
	p := m.pal()
	rows := []string{
		p.pill.Render(title),
		p.meta.Width(width - 4).MaxWidth(width - 4).MaxHeight(1).Render(selection),
		p.added.Width(width - 4).MaxWidth(width - 4).MaxHeight(1).Render(strings.ReplaceAll(m.noteDraft, "\n", "↵ ") + "▏"),
		p.footer.Width(width - 4).MaxWidth(width - 4).MaxHeight(1).Render("Ctrl+S save  ·  Enter newline  ·  Esc cancel"),
	}
	panel := lipgloss.NewStyle().Width(width).Padding(1, 2).Border(lipgloss.RoundedBorder()).BorderForeground(p.accent).Background(p.PanelBg)
	return panel.Render(lipgloss.JoinVertical(lipgloss.Left, rows...))
}

func (m reviewModel) overlayModal(base, modal string) string {
	rows := strings.Split(base, "\n")
	modalRows := strings.Split(modal, "\n")
	modalWidth := lipgloss.Width(modal)
	left := (m.width - modalWidth) / 2
	if left < 0 {
		left = 0
	}
	top := 1
	band := len(rows) - 2
	if band > len(modalRows) {
		top += (band - len(modalRows)) / 2
	}
	for index, modalRow := range modalRows {
		row := top + index
		if row < 0 || row >= len(rows) {
			continue
		}
		baseRow := rows[row]
		prefix := ansi.Truncate(baseRow, left, " ")
		if short := left - lipgloss.Width(prefix); short > 0 {
			prefix += strings.Repeat(" ", short)
		}
		suffix := ansi.TruncateLeft(baseRow, left+modalWidth, "")
		rows[row] = prefix + modalRow + suffix
	}
	return strings.Join(rows, "\n")
}

func (m reviewModel) reviewView() string {
	return m.diffView(m.width, 1, true)
}

func (m reviewModel) diffView(width, scrollbarWidth int, wide bool) string {
	var output strings.Builder
	p := m.pal()
	fileLabel := "No file"
	additions, deletions := 0, 0
	if len(m.files) > 0 {
		file := m.files[fileIndexAtLine(m.files, m.viewTop)]
		fileLabel = file.path
		additions, deletions = file.additions, file.deletions
	}
	statsRight := p.addsStat.Render(fmt.Sprintf("+%d", additions)) + p.gap.Render(" ") + p.delsStat.Render(fmt.Sprintf("-%d", deletions))
	statsGap := width - 2 - lipgloss.Width(" "+fileLabel) - lipgloss.Width(statsRight)
	var headerText string
	if statsGap > 0 {
		headerText = " " + fileLabel + strings.Repeat(" ", statsGap) + statsRight
	} else {
		headerText = " " + fileLabel + "  " + statsRight
	}
	visibleLines := m.pageSize()
	if m.height > 0 {
		visibleLines = max(visibleLines, 1)
	}
	output.WriteString(p.header.Width(width).MaxWidth(width).MaxHeight(1).Render(headerText))
	output.WriteByte('\n')
	contentWidth := max(width-scrollbarWidth, 1)
	var contentLines []string
	if m.noDiff {
		contentLines = []string{p.meta.Width(contentWidth).Render("Diff rendering disabled.")}
	} else if len(m.lines) == 0 {
		contentLines = []string{p.meta.Width(contentWidth).Render("No changes to review.")}
	} else {
		for index := m.scroll; index < len(m.lines) && len(contentLines) < visibleLines; index++ {
			line := m.lines[index]
			if isPatchPreamble(line) {
				if strings.HasPrefix(line, "diff --git ") {
					if label := fileHeaderAt(m.lines, index); label != "" {
						contentLines = append(contentLines, m.renderedFilenameRow(index, label, contentWidth))
					}
				}
				continue
			}
			contentLines = append(contentLines, m.renderDiffLine(index, line, m.styleForDiffLine(line)).Width(contentWidth).MaxWidth(contentWidth).MaxHeight(1).Render())
			for _, note := range m.notes {
				if note.replyTo == "" && note.end == index {
					contentLines = append(contentLines, m.renderNote(note, width-scrollbarWidth))
					for _, reply := range m.notes {
						if reply.replyTo == note.id {
							contentLines = append(contentLines, m.renderReply(reply, width-scrollbarWidth))
						}
					}
				}
			}
		}
	}
	if len(contentLines) > visibleLines {
		contentLines = contentLines[:visibleLines]
	}
	if wide {
		scrollbarLines := strings.Split(m.scrollbar(m.scroll, m.maxScroll(), visibleLines), "\n")
		for index, line := range contentLines {
			output.WriteString(line)
			if index < len(scrollbarLines) {
				output.WriteString(scrollbarLines[index])
			}
			output.WriteByte('\n')
		}
	} else {
		for _, line := range contentLines {
			output.WriteString(line)
			output.WriteByte('\n')
		}
	}
	for len(contentLines) < visibleLines {
		output.WriteByte('\n')
		contentLines = append(contentLines, "")
	}
	harness := m.agentHarness
	if harness == "" {
		harness = "agent"
	}
	suffix := ""
	if count := m.agentBoundCount(); count > 1 {
		suffix = p.footer.Copy().Faint(true).Render(fmt.Sprintf(" ×%d", count))
	}
	chips := p.brand.Render(" chunk")
	if m.agentBound {
		arrow := p.footer.Render(" → ")
		if m.agentWriter {
			chips += arrow + p.pill.Render(harness) + suffix
		} else {
			chips += p.footer.Copy().Faint(true).Render(" ⇀ ") + p.footer.Copy().Faint(true).Render(harness) + suffix
		}
	}
	chips += p.footer.Render("  ")
	room := max(width-lipgloss.Width(chips), 0)
	footer := "↑/↓ scroll · click/drag select · c comment · r refresh · q quit"
	if room >= 92 {
		footer = "↑/↓ scroll  ·  drag range  ·  c comment  ·  r refresh  ·  a agent  ·  q quit"
	} else if room < 64 {
		footer = "j/k scroll · c comment · r refresh · q quit"
	}
	if m.threadFocused && !m.composerActive {
		if room >= 64 {
			footer = "↑/↓ scroll · drag select · c comment · r reply · d delete · q quit"
		} else {
			footer = "c comment · r reply · d delete · q quit"
		}
	}
	if m.notice != "" {
		footer = m.notice
	}
	output.WriteString(chips + p.footer.Width(room).MaxWidth(room).MaxHeight(1).Render(footer))
	return output.String()
}

func (m reviewModel) renderedFilenameRow(fileStart int, filename string, width int) string {
	p := m.pal()
	style := p.header.Width(width).MaxWidth(width).MaxHeight(1)
	if m.hoveredRow == fileStart {
		style = style.Background(p.hover)
	}
	return style.Render(" " + filename)
}

func (m reviewModel) noteThreadAtMouseY(mouseY int) string {
	if mouseY < 1 {
		return ""
	}
	targetRow := mouseY - 1
	renderedRow := 0
	for index := m.scroll; index < len(m.lines) && renderedRow <= targetRow; index++ {
		line := m.lines[index]
		if isPatchPreamble(line) {
			if strings.HasPrefix(line, "diff --git ") && fileHeaderAt(m.lines, index) != "" {
				renderedRow++
			}
			continue
		}
		renderedRow++
		for _, note := range m.notes {
			if note.replyTo == "" && note.end == index {
				if renderedRow == targetRow {
					return note.id
				}
				renderedRow++
				for _, reply := range m.notes {
					if reply.replyTo == note.id {
						if renderedRow == targetRow {
							return note.id
						}
						renderedRow++
					}
				}
			}
		}
	}
	return ""
}

func (m reviewModel) renderNote(note reviewNote, width int) string {
	label := fmt.Sprintf("Comment L%d-L%d R%d-R%d", note.oldStart, note.oldEnd, note.newStart, note.newEnd)
	return m.pal().meta.Width(width).MaxWidth(width).MaxHeight(1).Render(label + ": " + sanitizeNote(note.body))
}

func (m reviewModel) renderReply(note reviewNote, width int) string {
	return m.pal().meta.Width(width).MaxWidth(width).MaxHeight(1).Render("  ↳ " + sanitizeNote(note.body))
}

func sanitizeNote(body string) string {
	return strings.Map(func(character rune) rune {
		if character < 0x20 && character != '\t' && character != '\n' {
			return ' '
		}
		return character
	}, body)
}

func (m reviewModel) styleForDiffLine(line string) lipgloss.Style {
	p := m.pal()
	switch {
	case strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++"):
		return p.added
	case strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---"):
		return p.removed
	case strings.HasPrefix(line, "@@"):
		return p.hunk
	default:
		return p.meta
	}
}

func isPatchPreamble(line string) bool {
	return strings.HasPrefix(line, "diff --git ") || strings.HasPrefix(line, "index ") || strings.HasPrefix(line, "--- ") || strings.HasPrefix(line, "+++ ")
}

func fileHeaderAt(lines []string, index int) string {
	for index >= 0 {
		line := lines[index]
		if strings.HasPrefix(line, "diff --git ") {
			fields := strings.Fields(line)
			if len(fields) >= 4 {
				return strings.TrimPrefix(fields[3], "b/")
			}
			return ""
		}
		if index > 0 && strings.HasPrefix(lines[index-1], "diff --git ") {
			return strings.TrimPrefix(strings.Fields(lines[index-1])[3], "b/")
		}
		index--
	}
	return ""
}

func (m reviewModel) renderDiffLine(index int, line string, style lipgloss.Style) lipgloss.Style {
	p := m.pal()
	if !isDiffContentLine(line) {
		return style.SetString(line)
	}
	marker := " "
	if glyph, bg, marked := m.rowMark(index); marked {
		marker = glyph
		style = style.Background(bg)
	} else if m.hoveredRow == index {
		style = style.Background(p.hover)
	}
	if !m.lineNumber {
		return style.SetString(m.paintMarkedLine(index, marker+line, line, false))
	}
	number := m.lineNumbers[index].new
	if number == 0 {
		number = m.lineNumbers[index].old
	}
	base := fmt.Sprintf("%s%4s %s", marker, numberOrBlank(number), line[1:])
	return style.SetString(m.paintMarkedLine(index, base, line, true))
}

// rowMark describes how a diff row is marked: the live selection and a
// finalized comment range share the range bar and differ only by background.
func (m reviewModel) rowMark(index int) (string, lipgloss.Color, bool) {
	p := m.pal()
	switch {
	case selectionIncludesLine(m.selectionActive, m.selectionStart, m.selectionEnd, index):
		return "▌", p.selected, true
	case noteCoversLine(m.notes, index):
		return "▌", p.noted, true
	}
	return "", "", false
}

func selectionIncludesLine(active bool, start, end, line int) bool {
	if !active {
		return false
	}
	if start > end {
		start, end = end, start
	}
	return line >= start && line <= end
}

func isDiffContentLine(line string) bool {
	return strings.HasPrefix(line, " ") || strings.HasPrefix(line, "+") && !strings.HasPrefix(line, "+++") || strings.HasPrefix(line, "-") && !strings.HasPrefix(line, "---")
}

func numberOrBlank(number int) string {
	if number == 0 {
		return ""
	}
	return fmt.Sprint(number)
}

func preferenceMarker(selected bool) string {
	if selected {
		return ">"
	}
	return " "
}

func (m reviewModel) threadActionsView() string {
	width := min(max(m.width-24, 28), 48)
	note := m.selectedNoteAtScroll()
	title := "Comment"
	body := ""
	if note != nil {
		replies := 0
		for _, candidate := range m.notes {
			if candidate.replyTo == note.id {
				replies++
			}
		}
		title = fmt.Sprintf("Comment L%d-L%d", note.start+1, note.end+1)
		if replies > 0 {
			title = fmt.Sprintf("%s · %d %s", title, replies, replyCountLabel(replies))
		}
		body = sanitizeNote(strings.ReplaceAll(note.body, "\n", "↵ "))
	}
	entries := []string{"Edit (e)", "Reply (r)", "Delete (d)"}
	p := m.pal()
	rows := []string{
		title,
		p.meta.Width(width - 4).MaxWidth(width - 4).MaxHeight(1).Render(body),
	}
	for index, entry := range entries {
		style := p.meta.Width(width - 4)
		if index == m.threadAction {
			style = style.Foreground(p.headerFg).Background(p.selected).Bold(true)
		}
		rows = append(rows, style.Render(fmt.Sprintf("%s %s", preferenceMarker(index == m.threadAction), entry)))
	}
	rows = append(rows, p.footer.Width(width-4).Render("Enter run  ·  e/r/d  ·  Esc close"))
	for index, row := range rows {
		if index == 0 {
			rows[index] = p.header.Width(width - 4).MaxWidth(width - 4).MaxHeight(1).Render(row)
		}
	}
	panel := lipgloss.NewStyle().Width(width).Padding(1, 2).Border(lipgloss.RoundedBorder()).BorderForeground(p.accent).Background(p.PanelBg)
	return panel.Render(lipgloss.JoinVertical(lipgloss.Left, rows...))
}

func replyCountLabel(replies int) string {
	if replies == 1 {
		return "reply"
	}
	return "replies"
}

func onOffLabel(on bool) string {
	if on {
		return "On"
	}
	return "Off"
}

func (m reviewModel) preferencesView() string {
	width := min(max(m.width-8, 36), 60)
	p := m.pal()
	panel := lipgloss.NewStyle().Width(width).Padding(1, 2).Border(lipgloss.RoundedBorder()).BorderForeground(p.accent).Background(p.PanelBg)
	header := p.header.Width(width - 4).Render("Preferences")
	lineNumberValue := "Off"
	if m.lineNumber {
		lineNumberValue = "On"
	}
	diffValue := "On"
	if m.noDiff {
		diffValue = "Off"
	}
	motionValue := onOffLabel(m.motionOn)
	pairValue := onOffLabel(m.autoConnect)
	reloadValue := onOffLabel(m.autoRefresh)
	themeValue := m.theme
	if m.preview != "" {
		themeValue = m.preview
	}
	entries := []string{
		fmt.Sprintf("%s Line numbers     [%s]", preferenceMarker(m.preferenceSelection == 0), lineNumberValue),
		fmt.Sprintf("%s Diff rendering   [%s]", preferenceMarker(m.preferenceSelection == 1), diffValue),
		fmt.Sprintf("%s Theme              [%s]", preferenceMarker(m.preferenceSelection == 2), themeValue),
		fmt.Sprintf("%s Motion effects   [%s]", preferenceMarker(m.preferenceSelection == 3), motionValue),
		fmt.Sprintf("%s Auto-pair agent  [%s]", preferenceMarker(m.preferenceSelection == 4), pairValue),
		fmt.Sprintf("%s Auto-refresh     [%s]", preferenceMarker(m.preferenceSelection == 5), reloadValue),
	}
	rows := make([]string, 0, len(entries)+2)
	rows = append(rows, header)
	for index, entry := range entries {
		style := p.meta.Width(width - 4)
		if index == m.preferenceSelection {
			style = style.Foreground(p.headerFg).Background(p.selected).Bold(true)
		}
		rows = append(rows, style.Render(entry))
	}
	rows = append(rows, p.footer.Width(width-4).Render("Enter select · Esc close"))
	return panel.Render(lipgloss.JoinVertical(lipgloss.Left, rows...))
}

// scrollbar draws a twig-style track: dim │ cells with a bold ┃ thumb sized
// to the visible fraction of the document and placed by scroll offset.
func (m reviewModel) scrollbar(position, maximum, height int) string {
	if height < 1 {
		return ""
	}
	p := m.pal()
	track := p.track.Render("│")
	thumb := p.thumb.Render("┃")
	if maximum <= 0 {
		return strings.Repeat(track+"\n", height-1) + track
	}
	total := maximum + height
	thumbLen := max(1, height*height/total)
	off := min(max(position, 0), maximum)
	thumbStart := off * (height - thumbLen) / maximum
	rows := make([]string, height)
	for index := range rows {
		rows[index] = track
		if index >= thumbStart && index < thumbStart+thumbLen {
			rows[index] = thumb
		}
	}
	return strings.Join(rows, "\n")
}

func Start(patch []byte, noDiff bool, reload func() ([]byte, error), target ReviewTarget) error {
	model := newReviewModel(patch, noDiff)
	model.reload = reload
	model.reloadFor = target.ReloadFor
	model.motionOn = true
	// Live reviews pair and refresh on their own unless the user stored the
	// opposite preference; attachStore applies any saved choice.
	model.autoConnect = true
	model.autoRefresh = true
	model.sessionRepo = target.RepoRoot
	var st *store.Store
	if opened, err := store.Open("", store.Options{}); err == nil {
		defer opened.Close()
		st = opened
		model.attachStore(st)
		model.attachNotes(st, target.RepoRoot, target.DiffKey)
	}
	var service *sessionService
	var srv *session.Server
	if st != nil && target.RepoRoot != "" {
		service, srv = startSessionControl(st, target)
		if srv != nil {
			model.eventSink = func(event session.Event) { srv.Publish(event) }
			model.revokeBridge = srv.Revoke
			model.unblockBridge = srv.Unblock
		} else {
			service = nil
		}
	}
	if service != nil {
		model.sessionID = service.Row().ID
		model.eventLog = service.logf
		model.epochSync = func(epoch int) { service.setState(store.StateActive, epoch) }
	}
	program := tea.NewProgram(model, tea.WithAltScreen(), tea.WithMouseCellMotion())
	if service != nil {
		service.sender.Store(program)
		go srv.Serve()
		service.setState(store.StateActive, 0)
		defer service.shutdown(srv)
	}
	_, err := program.Run()
	return err
}
