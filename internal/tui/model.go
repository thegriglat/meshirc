package tui

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textinput"
	tea "github.com/charmbracelet/bubbletea"

	"github.com/thegriglat/meshirc/internal/chat"
	"github.com/thegriglat/meshirc/internal/keys"
	"github.com/thegriglat/meshirc/internal/model"
)

const (
	historyPage  = 200
	maxInputHist = 500
)

// --- messages ---

type eventMsg struct{ ev chat.Event }
type eventsClosedMsg struct{}

// channelsMsg carries the initially joined channels.
type channelsMsg struct{ chans []model.Channel }

// historyMsg carries a History result. older = scrollback page.
type historyMsg struct {
	buffer string
	msgs   []model.Message
	older  bool
	err    error
}

// lineMsg appends a notice (or error, when err != nil) to a buffer. A
// non-empty link is shown on its own line(s) after the notice, unindented,
// so it can be copied in full.
type lineMsg struct {
	buffer string
	text   string
	link   string
	err    error
}

// openMsg makes sure a buffer exists, optionally switches to it and adds a
// notice line there.
type openMsg struct {
	buffer string
	focus  bool
	text   string
	link   string // shown after text like lineMsg.link
}

type nickMsg struct{ nick string }

// completion holds the state of an in-progress Tab completion.
type completion struct {
	active bool
	head   []rune // input before the completed word
	tail   []rune // input after the cursor
	cands  []string
	idx    int
	atBOL  bool
	path   bool   // /share path completion: cands are whole quoted words, no separator
	last   string // input value after the last completion
}

// Model is the bubbletea model of the UI.
type Model struct {
	b      chat.Backend
	ctx    context.Context
	cancel context.CancelFunc

	buffers []*buffer
	cur     int

	input   textinput.Model
	hist    []string
	histIdx int
	draft   string
	comp    completion
	emo     picker    // emoticon popup (picker.go)
	cmdp    cmdPopup  // command popup (cmdpopup.go)
	pathp   pathPopup // /share and /open path popup (pathpopup.go)
	bufp    bufPopup  // /goto popup (bufpopup.go)
	nav     navState  // Ctrl+X, "new below" (nav.go)

	width, height int
	sideOff       int                // first buffer shown in the sidebar (see layout)
	marks         map[*buffer]*item  // read marker: last item seen when the buffer was left
	detached      map[string]*buffer // buffers not open whose files /files all numbered

	nick, selfID string
	peers        map[string]int
	net          netState    // network state and presence (netstatus.go)
	mem          memberPanel // member list (members.go)

	listen        bool            // arm the event listener (false in tests)
	pendingSwitch map[string]bool // channels the user asked to join
	pendingLink   bool            // /join <link> in flight: focus next EvJoined
	ask           *shareAsk       // dropped files or a multi-line paste waiting for Enter/Esc
	artMode       artMode         // how blocks show (block.go; /set art)
	artDir        string          // the user's /art folder (artcmd.go)
	declined      string          // the line whose share was declined: Enter sends it as text
	quitting      bool

	misc miscState // /away, /set highlight and bell, focus (misc.go)
}

func newModel(b chat.Backend, listen bool) *Model {
	ctx, cancel := context.WithCancel(context.Background())
	ti := textinput.New()
	ti.Prompt = "> "
	ti.PromptStyle = styleAccent
	ti.PlaceholderStyle = styleDim
	ti.CharLimit = 4000
	ti.Focus()
	m := &Model{
		b:             b,
		ctx:           ctx,
		cancel:        cancel,
		input:         ti,
		nick:          b.Nick(),
		selfID:        b.SelfID(),
		peers:         map[string]int{},
		listen:        listen,
		pendingSwitch: map[string]bool{},
		marks:         map[*buffer]*item{},
		detached:      map[string]*buffer{},
		width:         80,
		height:        24,
	}
	m.loadSettings()
	m.buffers = []*buffer{newBuffer("", "status")}
	m.status().items = append(m.status().items, &item{kind: itemNotice, ts: time.Now(),
		text: "welcome to meshirc — /join #chan to start, /help for commands"})
	return m
}

// Init implements tea.Model.
func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{textinput.Blink, m.loadChannelsCmd()}
	if m.listen {
		cmds = append(cmds, m.waitEvent())
	}
	return tea.Batch(cmds...)
}

func (m *Model) waitEvent() tea.Cmd {
	ch := m.b.Events()
	return func() tea.Msg {
		ev, ok := <-ch
		if !ok {
			return eventsClosedMsg{}
		}
		return eventMsg{ev}
	}
}

func (m *Model) loadChannelsCmd() tea.Cmd {
	b := m.b
	return func() tea.Msg { return channelsMsg{b.Channels()} }
}

func (m *Model) historyCmd(buf string, before model.Cursor) tea.Cmd {
	b := m.b
	older := !before.IsZero()
	hist := func() tea.Msg {
		msgs, err := b.History(buf, historyPage, before)
		return historyMsg{buffer: buf, msgs: msgs, older: older, err: err}
	}
	if !older && strings.HasPrefix(buf, "#") {
		return tea.Batch(hist, m.membersCmd(buf))
	}
	return hist
}

// --- buffer helpers ---

func (m *Model) status() *buffer  { return m.buffers[0] }
func (m *Model) current() *buffer { return m.buffers[m.cur] }

func (m *Model) find(name string) (int, *buffer) {
	for i, b := range m.buffers {
		if b.name == name {
			return i, b
		}
	}
	return -1, nil
}

// isPublic reports whether the joined channel name has no secret.
func (m *Model) isPublic(name string) bool {
	for _, c := range m.b.Channels() {
		if c.Name == name {
			return c.Secret == ""
		}
	}
	return false
}

// bufferTitle is the sidebar title of a new buffer called name.
func (m *Model) bufferTitle(name string) string {
	if strings.HasPrefix(name, "@") {
		return dmTitle(m.b.NickOf(name[1:]), name[1:])
	}
	return name
}

// verbaVolant heads every DM buffer: DMs are not stored, they live only
// while the program runs ("scripta manent" are the channels).
const verbaVolant = "-- verba volant --"

// ensure returns the buffer called name, creating it if needed. Channels are
// kept before DMs in the sidebar.
func (m *Model) ensure(name string) (*buffer, bool) {
	if _, b := m.find(name); b != nil {
		return b, false
	}
	nb := m.detached[name] // files numbered by /files all before it was open
	if nb != nil {
		delete(m.detached, name)
		nb.title = m.bufferTitle(name)
	} else {
		nb = newBuffer(name, m.bufferTitle(name))
	}
	if nb.isChannel() {
		nb.public = m.isPublic(name)
		m.loadTopic(nb)
	}
	if nb.isDM() {
		nb.items = append([]*item{{kind: itemNotice, ts: time.Now(), text: verbaVolant, top: true}}, nb.items...)
	}
	nb.notify = m.b.NotifyLevel(name)
	pos := len(m.buffers)
	if nb.isChannel() {
		for i, b := range m.buffers {
			if b.isDM() {
				pos = i
				break
			}
		}
	}
	m.buffers = append(m.buffers, nil)
	copy(m.buffers[pos+1:], m.buffers[pos:])
	m.buffers[pos] = nb
	if pos <= m.cur {
		m.cur++ // keep the same buffer focused
	}
	m.revealCur()
	return nb, true
}

// dmTitle renders the sidebar title of a DM buffer: "@nick·abcd".
func dmTitle(nick, peerID string) string {
	nick = sanitize(nick)
	if nick == "" || nick == shortID(peerID) {
		return "@" + shortID(peerID)
	}
	if strings.Contains(nick, "·") {
		return "@" + nick
	}
	return "@" + displayNick(nick, peerID)
}

func (m *Model) closeBuffer(name string) {
	i, _ := m.find(name)
	if i <= 0 {
		return
	}
	delete(m.marks, m.buffers[i])
	m.buffers = append(m.buffers[:i], m.buffers[i+1:]...)
	if m.cur >= i && m.cur > 0 {
		m.cur--
	}
	m.revealCur()
}

func (m *Model) focus(i int) {
	if i < 0 || i >= len(m.buffers) {
		return
	}
	if old := m.current(); i != m.cur {
		// the read marker of the buffer being left: "new messages" will
		// be drawn below what was last seen there
		m.marks[old] = nil
		if n := len(old.items); n > 0 {
			m.marks[old] = old.items[n-1]
		}
	}
	m.cur = i
	b := m.buffers[i]
	b.unread, b.highlight, b.activity = 0, false, false
	m.comp = completion{}
	m.revealCur()
}

func (m *Model) focusName(name string) {
	if i, _ := m.find(name); i >= 0 {
		m.focus(i)
	}
}

// addLine appends a notice/error/transfer line to buffer name (unknown
// channel buffers fall back to status).
func (m *Model) addLine(name string, kind itemKind, text string) {
	m.addLineLink(name, kind, text, "")
}

// addLineLink is addLine followed, if link != "", by the link on its own
// unindented line(s) (see itemLink).
func (m *Model) addLineLink(name string, kind itemKind, text, link string) {
	b := m.lineTarget(name)
	if b == nil {
		b = m.status()
		if name != "" {
			text = "[" + name + "] " + text
		}
	}
	now := time.Now()
	m.appendItem(b, &item{kind: kind, ts: now, text: sanitize(text)})
	if link != "" {
		m.appendItem(b, &item{kind: itemLink, ts: now, text: sanitize(link)})
	}
	if b != m.current() && b.notifyLevel() != chat.NotifyNone {
		b.activity = true
	}
}

func (m *Model) lineTarget(name string) *buffer {
	if name == "" {
		return m.status()
	}
	if _, b := m.find(name); b != nil {
		return b
	}
	if strings.HasPrefix(name, "@") {
		b, _ := m.ensure(name)
		return b
	}
	return nil
}

func (m *Model) appendItem(b *buffer, it *item) {
	b.insert(it)
	m.adjustScroll(b, it)
}

// adjustScroll keeps a scrolled-up view stable when lines are inserted below
// the visible part.
func (m *Model) adjustScroll(b *buffer, it *item) {
	if b.scroll > 0 {
		b.scroll += m.rowDelta(b, it)
	}
}

func (m *Model) addMessage(msg model.Message) {
	b, _ := m.ensure(msg.Buffer)
	if b.isDM() && !msg.Mine && msg.Nick != "" {
		b.title = dmTitle(msg.Nick, msg.Author)
	}
	it := b.addMessage(msg, m.nick)
	if it == nil {
		return
	}
	m.noteMessage(b, it)
	m.adjustScroll(b, it)
	m.noteBelow(b, msg.Mine)
	if b == m.current() || msg.Mine {
		return
	}
	if isInvite(it) {
		m.addLine(m.current().name, itemNotice, inviteNotice(msg))
	}
	m.countMessage(b, it)
}

// --- update ---

// Update implements tea.Model.
func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if cmd, ok := m.updateMisc(msg); ok {
		return m, cmd
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = max(msg.Width, 0), max(msg.Height, 0)
		m.fitInput(m.layout())
		m.clampScroll(m.current())
		m.revealCur()
		return m, nil

	case tea.MouseMsg:
		return m, m.handleMouse(msg)

	case acceptedMsg:
		return m, m.applyAccepted(msg)

	case xferFailedMsg:
		m.applyXferFailed(msg)
		return m, nil

	case tea.KeyMsg:
		return m.handleKey(msg)

	case eventMsg:
		cmd := m.handleEvent(msg.ev)
		if m.listen {
			cmd = tea.Batch(cmd, m.waitEvent())
		}
		return m, cmd

	case syntheticEvent:
		return m, m.handleEvent(msg.ev)

	case eventsClosedMsg:
		m.addLine("", itemError, "backend event stream closed")
		return m, nil

	case channelsMsg:
		var cmds []tea.Cmd
		for _, c := range msg.chans {
			if _, created := m.ensure(c.Name); created {
				cmds = append(cmds, m.historyCmd(c.Name, model.Cursor{}))
			}
		}
		return m, tea.Batch(cmds...)

	case historyMsg:
		m.applyHistory(msg)
		return m, nil

	case filesMsg:
		m.showFiles(msg)
		return m, nil

	case lineMsg:
		if msg.err != nil {
			m.addLine(msg.buffer, itemError, msg.err.Error())
		} else if msg.text != "" {
			m.addLineLink(msg.buffer, itemNotice, msg.text, msg.link)
		}
		return m, nil

	case openMsg:
		b, created := m.ensure(msg.buffer)
		var cmd tea.Cmd
		if created && !b.isStatus() {
			cmd = m.historyCmd(msg.buffer, model.Cursor{})
		}
		if msg.focus {
			m.focusName(msg.buffer)
		}
		if msg.text != "" {
			m.addLineLink(msg.buffer, itemNotice, msg.text, msg.link)
		}
		return m, cmd

	case nickMsg:
		m.nick = msg.nick
		return m, nil

	case membersMsg:
		m.applyMembers(msg)
		return m, nil

	case applyMsg:
		return m, msg(m)
	}

	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

func (m *Model) applyHistory(msg historyMsg) {
	_, b := m.find(msg.buffer)
	if b == nil {
		return
	}
	if msg.older {
		b.loadingOlder = false
	}
	if msg.err != nil {
		m.addLine(msg.buffer, itemError, "history: "+msg.err.Error())
		return
	}
	added := 0
	for _, mm := range msg.msgs {
		mm.Buffer = msg.buffer
		// older lines land above the view: the offset from the bottom
		// stays valid, so no scroll adjustment.
		if it := b.addMessage(mm, m.nick); it != nil {
			m.markHighlight(it)
			added++
		}
	}
	if msg.older && added == 0 {
		b.noMoreHistory = true
		m.addLine(msg.buffer, itemNotice, "beginning of history")
	}
}

func (m *Model) handleEvent(ev chat.Event) tea.Cmd {
	switch ev.Type {
	case chat.EvMessage:
		if ev.Msg != nil {
			msg := *ev.Msg
			if msg.Buffer == "" {
				msg.Buffer = ev.Buffer
			}
			if msg.Buffer == "" {
				return nil
			}
			m.addMessage(msg)
			return m.afterMessage(msg)
		}
	case chat.EvJoined:
		if ev.Buffer == "" {
			return nil
		}
		_, created := m.ensure(ev.Buffer)
		if m.pendingSwitch[ev.Buffer] || m.pendingLink {
			delete(m.pendingSwitch, ev.Buffer)
			m.pendingLink = false
			m.focusName(ev.Buffer)
		}
		if created {
			return m.historyCmd(ev.Buffer, model.Cursor{})
		}
	case chat.EvParted:
		m.closeBuffer(ev.Buffer)
		delete(m.peers, ev.Buffer)
	case chat.EvNotice:
		m.addLine(ev.Buffer, itemNotice, ev.Text)
	case chat.EvWarning:
		m.addWarning(ev.Buffer, ev.Text)
	case chat.EvError:
		if ev.Xfer != nil {
			return m.handleTransfer(ev)
		}
		m.addLine(ev.Buffer, itemError, ev.Text)
	case chat.EvTransfer:
		return m.handleTransfer(ev)
	case chat.EvDeleted:
		m.applyDeleted(ev)
	case chat.EvTopic:
		m.applyTopic(ev)
	case chat.EvAway:
		m.applyAway(ev)
	case chat.EvPeers:
		return m.applyPeers(ev)
	case chat.EvPresence:
		m.applyPresence(ev)
	case chat.EvNick:
		if ev.Text != "" {
			m.nick = ev.Text
			m.addLine("", itemNotice, "you are now known as "+ev.Text)
		}
	case chat.EvDMOpened:
		if strings.HasPrefix(ev.Buffer, "@") {
			b, _ := m.ensure(ev.Buffer)
			if ev.Text != "" {
				b.title = dmTitle(ev.Text, ev.Buffer[1:])
			}
		}
	}
	return nil
}

func (m *Model) handleKey(k tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.emo.open && m.pickerKey(k) || m.pathKey(k) || m.bufKey(k) || m.cmdPopupKey(k) {
		return m, nil
	}
	if k.Type != tea.KeyTab {
		m.comp.active = false
	}
	if m.ask != nil {
		switch k.Type {
		case tea.KeyCtrlC:
			return m, m.quit()
		case tea.KeyEnter:
			return m, m.answerShare(true)
		case tea.KeyEsc:
			return m, m.answerShare(false)
		}
		return m, nil // anything else would be a surprise answer
	}
	// Drag-and-drop with bracketed paste: a paste into the empty input that
	// is all paths of existing files asks right away.
	if k.Paste && strings.TrimSpace(m.input.Value()) == "" {
		text := string(k.Runes)
		if paths := droppedFiles(text); paths != nil {
			m.askShare(strings.TrimSpace(text), paths)
			return m, nil
		}
	}
	if k.Paste && m.pasteBlock(k) {
		return m, nil
	}
	if cmd, ok := m.navKey(k); ok {
		return m, cmd
	}
	switch k.Type {
	case tea.KeyCtrlC:
		return m, m.quit()
	case tea.KeyEnter:
		return m, m.submit()
	case tea.KeyCtrlN:
		m.focus((m.cur + 1) % len(m.buffers))
		return m, nil
	case tea.KeyCtrlP:
		m.focus((m.cur - 1 + len(m.buffers)) % len(m.buffers))
		return m, nil
	case tea.KeyTab:
		m.complete() // the path popup stays closed until the next typing key
		return m, nil
	case tea.KeyF2:
		return m, m.toggleMembers()
	case bufHotkey:
		m.bufOpen()
		return m, nil
	case tea.KeyUp:
		m.histPrev()
		return m, nil
	case tea.KeyDown:
		m.histNext()
		return m, nil
	case tea.KeyPgUp:
		return m, m.scrollUp(m.page())
	case tea.KeyPgDown:
		m.scrollDown(m.page())
		return m, nil
	case tea.KeyRunes:
		if k.Alt && len(k.Runes) == 1 && k.Runes[0] >= '1' && k.Runes[0] <= '9' {
			m.focus(int(k.Runes[0] - '1'))
			return m, nil
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(k)
	m.pickerSync(k)
	m.cmdSync()
	m.pathSync()
	m.bufSync()
	return m, cmd
}

func (m *Model) quit() tea.Cmd {
	if m.quitting {
		return nil
	}
	m.quitting = true
	m.cancel()
	b := m.b
	return func() tea.Msg {
		_ = b.Close()
		return tea.QuitMsg{}
	}
}

// --- scrolling ---

func (m *Model) timelineWidth() int { return m.layout().tlW }

func (m *Model) timelineHeight() int { return m.layout().mainH }

// bufferRows renders b for the current timeline width: the lines and, for
// each, the item it belongs to (nil for separators; see daysep.go).
func (m *Model) bufferRows(b *buffer) ([]string, []*item) {
	return m.timelineRows(b, m.timelineWidth())
}

func (m *Model) bufferLines(b *buffer) []string {
	lines, _ := m.bufferRows(b)
	return lines
}

func (m *Model) maxScroll(b *buffer) int {
	return max(len(m.bufferLines(b))-m.timelineHeight(), 0)
}

func (m *Model) clampScroll(b *buffer) {
	b.scroll = max(min(b.scroll, m.maxScroll(b)), 0)
}

// page is the PgUp/PgDn step.
func (m *Model) page() int { return max(m.timelineHeight()-1, 1) }

// scrollUp scrolls the current buffer n lines back; when already at the top
// it asks the backend for older history.
func (m *Model) scrollUp(n int) tea.Cmd {
	b := m.current()
	m.leaveBottom(b)
	ms := m.maxScroll(b)
	atTop := b.scroll >= ms
	b.scroll = min(b.scroll+n, ms)
	if atTop && !b.isStatus() && !b.loadingOlder && !b.noMoreHistory {
		b.loadingOlder = true
		return m.historyCmd(b.name, b.oldestCursor())
	}
	return nil
}

func (m *Model) scrollDown(n int) {
	b := m.current()
	b.scroll = max(b.scroll-n, 0)
}

// publicWarning is shown on joining a channel without a secret.
const publicWarning = "public channel: anyone who knows the name can read it; " +
	"for a private one use /create #name"

// --- input history ---

func (m *Model) histPrev() {
	if m.histIdx == 0 || len(m.hist) == 0 {
		return
	}
	if m.histIdx == len(m.hist) {
		m.draft = m.input.Value()
	}
	m.histIdx--
	m.input.SetValue(m.hist[m.histIdx])
	m.input.CursorEnd()
}

func (m *Model) histNext() {
	if m.histIdx >= len(m.hist) {
		return
	}
	m.histIdx++
	if m.histIdx == len(m.hist) {
		m.input.SetValue(m.draft)
	} else {
		m.input.SetValue(m.hist[m.histIdx])
	}
	m.input.CursorEnd()
}

// --- completion ---

func (m *Model) complete() {
	if m.comp.active && len(m.comp.cands) > 0 && m.input.Value() == m.comp.last {
		m.comp.idx = (m.comp.idx + 1) % len(m.comp.cands)
		m.applyCompletion()
		return
	}
	val := []rune(m.input.Value())
	pos := min(m.input.Position(), len(val))
	if m.completePath(val, pos) || m.completeCmdChan(val, pos) {
		return
	}
	start := pos
	for start > 0 && val[start-1] != ' ' {
		start--
	}
	prefix := strings.ToLower(string(val[start:pos]))
	b := m.current()
	var who []string
	if b.isChannel() {
		who = m.b.Who(b.name)
	}
	var seen []string
	for n := range b.nicks {
		seen = append(seen, n)
	}
	if b.isDM() {
		seen = append(seen, strings.TrimPrefix(b.title, "@"))
	}
	var cands []string
	for _, c := range completionCandidates(who, seen) {
		if strings.EqualFold(c, m.nick) && prefix == "" {
			continue
		}
		if strings.HasPrefix(strings.ToLower(c), prefix) {
			cands = append(cands, c)
		}
	}
	if len(cands) == 0 {
		return
	}
	m.comp = completion{
		active: true,
		head:   append([]rune(nil), val[:start]...),
		tail:   append([]rune(nil), val[pos:]...),
		cands:  cands,
		atBOL:  start == 0,
	}
	m.applyCompletion()
}

func (m *Model) applyCompletion() {
	c := m.comp
	word := c.cands[c.idx]
	if c.path {
		ins := string(c.head) + word
		m.input.SetValue(ins + string(c.tail))
		m.input.SetCursor(len([]rune(ins)))
		m.comp.last = m.input.Value()
		return
	}
	sep := " "
	if c.atBOL {
		sep = ": "
	}
	tail := string(c.tail)
	if strings.HasPrefix(tail, " ") {
		sep = strings.TrimSuffix(sep, " ")
	}
	ins := string(c.head) + word + sep
	m.input.SetValue(ins + tail)
	m.input.SetCursor(len([]rune(ins)))
	m.comp.last = m.input.Value()
}

// --- submit ---

func (m *Model) submit() tea.Cmd {
	line := m.input.Value()
	m.input.SetValue("")
	if strings.TrimSpace(line) != "" {
		if len(m.hist) == 0 || m.hist[len(m.hist)-1] != line {
			m.hist = append(m.hist, line)
			if len(m.hist) > maxInputHist {
				m.hist = m.hist[len(m.hist)-maxInputHist:]
			}
		}
	}
	m.histIdx, m.draft = len(m.hist), ""
	cmd, err := ParseCommand(line)
	// A line that is all paths of existing files (typed, or dropped on a
	// terminal without bracketed paste) is not sent before a yes: unknown
	// "/commands" (absolute paths) and plain text are checked; "//..." is
	// the explicit way to send text starting with a slash.
	maybePath := (err != nil || cmd.Kind == CmdText) && !strings.HasPrefix(line, "//")
	if maybePath && line != m.declined {
		if paths := droppedFiles(line); paths != nil {
			m.askShare(line, paths)
			return nil
		}
	}
	m.declined = ""
	if err != nil {
		m.addLine(m.current().name, itemError, err.Error())
		return nil
	}
	m.current().scroll = 0
	return m.execute(cmd)
}

var errNoChannel = errors.New("join a channel first (/join #chan)")

// targetChannel resolves an optional channel argument against the current
// buffer.
func (m *Model) targetChannel(ch string) (string, error) {
	if ch != "" {
		return ch, nil
	}
	if b := m.current(); b.isChannel() {
		return b.name, nil
	}
	return "", errors.New("not in a channel buffer: name a #channel")
}

// do runs a backend call in a tea.Cmd and reports errors to buffer.
func (m *Model) do(buffer string, f func(ctx context.Context) (tea.Msg, error)) tea.Cmd {
	ctx := m.ctx
	return func() tea.Msg {
		msg, err := f(ctx)
		if err != nil {
			return lineMsg{buffer: buffer, err: err}
		}
		return msg
	}
}

func (m *Model) execute(c Command) tea.Cmd {
	b := m.b
	cur := m.current()
	here := cur.name
	fail := func(err error) tea.Cmd {
		m.addLine(here, itemError, err.Error())
		return nil
	}
	switch c.Kind {
	case CmdNone:
		return nil

	case CmdText, CmdMe:
		if !cur.isChannel() && !cur.isDM() {
			return fail(errNoChannel)
		}
		kind := model.KindText
		if c.Kind == CmdMe {
			kind = model.KindAction
		}
		return m.do(here, func(ctx context.Context) (tea.Msg, error) {
			return nil, b.Send(ctx, here, kind, c.Text)
		})

	case CmdJoin:
		m.pendingSwitch[c.Channel] = true
		_, had := m.find(c.Channel)
		return m.do(here, func(ctx context.Context) (tea.Msg, error) {
			if err := b.Join(ctx, c.Channel, c.Secret); err != nil {
				return nil, err
			}
			om := openMsg{buffer: c.Channel, focus: true}
			if c.Secret == "" && had == nil {
				om.text = publicWarning
			}
			return om, nil
		})

	case CmdJoinLink:
		m.pendingLink = true
		return m.do(here, func(ctx context.Context) (tea.Msg, error) {
			return nil, b.JoinLink(ctx, c.Link)
		})

	case CmdCreate:
		m.pendingSwitch[c.Channel] = true
		return m.do(here, func(ctx context.Context) (tea.Msg, error) {
			link, err := b.Create(ctx, c.Channel)
			if err != nil {
				return nil, err
			}
			return openMsg{buffer: c.Channel, focus: true,
				text: "created private channel " + c.Channel + ", invite link:", link: link}, nil
		})

	case CmdPart:
		ch, err := m.targetChannel(c.Channel)
		if err != nil {
			return fail(err)
		}
		return m.do(here, func(context.Context) (tea.Msg, error) {
			if err := b.Part(ch); err != nil {
				return nil, err
			}
			return eventMsgNoRearm(chat.Event{Type: chat.EvParted, Buffer: ch}), nil
		})

	case CmdNick:
		return m.do(here, func(context.Context) (tea.Msg, error) {
			if err := b.SetNick(c.Nick); err != nil {
				return nil, err
			}
			return nickMsg{c.Nick}, nil
		})

	case CmdMsg:
		return m.do(here, func(ctx context.Context) (tea.Msg, error) {
			buf, err := b.Msg(ctx, c.Target, c.Text)
			if err != nil {
				return nil, err
			}
			return openMsg{buffer: buf, focus: true}, nil
		})

	case CmdInvite:
		ch, err := m.targetChannel(c.Channel)
		if err != nil {
			return fail(err)
		}
		return m.do(here, func(ctx context.Context) (tea.Msg, error) {
			link, err := b.Invite(ctx, c.Target, ch)
			if err != nil {
				return nil, err
			}
			if link != "" {
				return lineMsg{buffer: here, text: "invite link for " + c.Target +
					" (only they can open it; pass it on through any messenger):", link: link}, nil
			}
			return lineMsg{buffer: here, text: "invited " + m.inviteeName(c.Target) + " to " + ch}, nil
		})

	case CmdLink:
		ch, err := m.targetChannel(c.Channel)
		if err != nil {
			return fail(err)
		}
		return m.do(here, func(context.Context) (tea.Msg, error) {
			link, err := b.InviteLink(ch)
			if err != nil {
				return nil, err
			}
			return lineMsg{buffer: here, text: "invite link for " + ch + ":", link: link}, nil
		})

	case CmdShare:
		if !cur.isChannel() {
			return fail(errors.New("/share works in a channel buffer"))
		}
		return m.share(here, c.Paths)

	case CmdGet:
		if cur.isStatus() {
			return fail(errors.New("/get works in the buffer where the file was shared"))
		}
		if c.CID == "" {
			return m.getFile(cur, c.Num, c.Dir)
		}
		if e := cur.fileByPrefix(c.CID); e != nil {
			return m.download(cur, e, c.Dir, false)
		}
		return m.do(here, func(ctx context.Context) (tea.Msg, error) {
			return nil, b.Get(ctx, here, c.CID, c.Dir)
		})

	case CmdOpen:
		if len(c.Paths) == 1 {
			return m.launch(here, c.Paths[0])
		}
		e, err := cur.fileByNum(c.Num)
		if err != nil {
			return fail(err)
		}
		return m.openEntry(cur, e)

	case CmdFiles:
		// in the status buffer there are no files of its own: list all
		return m.filesCmd(here, c.All || cur.isStatus(), c.Text)

	case CmdWho:
		ch, err := m.targetChannel(c.Channel)
		if err != nil {
			return fail(err)
		}
		return m.do(here, func(context.Context) (tea.Msg, error) {
			who := b.Who(ch)
			if len(who) == 0 {
				return lineMsg{buffer: here, text: ch + ": nobody seen yet"}, nil
			}
			return lineMsg{buffer: here, text: fmt.Sprintf("%s (%d): %s", ch, len(who), strings.Join(who, " "))}, nil
		})

	case CmdID:
		m.addLineLink(here, itemNotice, "your ID card — share this so others can "+
			"/invite you with an addressed link (only you can open it):", b.IDCard())
		return nil

	case CmdPeers:
		m.addLine(here, itemNotice, m.peersText(cur))
		return nil

	case CmdMembers:
		return m.toggleMembers()

	case CmdHelp:
		for _, l := range helpLines {
			m.addLine(here, itemNotice, l)
		}
		return nil

	case CmdQuit:
		return m.quit()

	case CmdAccept:
		it, err := m.findInvite(c.Channel)
		if err != nil {
			return fail(err)
		}
		return m.acceptInvite(it)

	case CmdDelete, CmdRekey:
		return m.executeModeration(c)
	case CmdReply:
		return m.executeReply(c)

	case CmdArt:
		return m.executeArt(c)

	case CmdBuffer:
		return m.executeBuffer(c)

	case CmdTopic, CmdClose, CmdQuery:
		return m.executeTopic(c)

	case CmdAway, CmdPing, CmdRetry, CmdSet:
		return m.executeMisc(c)

	case CmdWhois, CmdIgnore, CmdUnignore, CmdNotify:
		return m.executePeers(c)

	case CmdClear:
		cur.items = nil
		cur.scroll = 0
		cur.noMoreHistory = true
		return nil
	}
	return nil
}

// eventMsgNoRearm wraps a synthesized event; it is handled like a backend
// event but must not re-arm the listener (that would add a second reader).
type syntheticEvent struct{ ev chat.Event }

func eventMsgNoRearm(ev chat.Event) tea.Msg { return syntheticEvent{ev} }

// inviteeName is how an /invite target is shown: an ID card as the nick of
// its peer ("peer·abcd" if unknown), anything else as typed.
func (m *Model) inviteeName(target string) string {
	card, ok := strings.CutPrefix(target, keys.IDCardPrefix)
	pid, _, _ := strings.Cut(card, "?")
	if !ok || pid == "" {
		return target
	}
	nick := stripShort(m.b.NickOf(pid))
	if nick == "" {
		nick = "peer"
	}
	return displayNick(nick, pid)
}
