package tui

import (
	"bytes"
	"context"
	"fmt"
	"image"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"charm.land/bubbles/v2/textarea"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/kvkenyon/slack-rex/internal/config"
	"github.com/kvkenyon/slack-rex/internal/rex"
	"github.com/kvkenyon/slack-rex/internal/rpc"
	"github.com/kvkenyon/slack-rex/internal/service"
	"github.com/kvkenyon/slack-rex/internal/store"
	"github.com/kvkenyon/slack-rex/internal/updater"
	"github.com/kvkenyon/slack-rex/internal/version"
)

// Options configures how the TUI starts (full workspace vs. focused pop-out tab/float).
type Options struct {
	CollapsePath string
	SocketPath   string
	TeamID       string
	Channel      string // When set, starts in focused pop-out mode for this channel
	ThreadTS     string // When set with Channel, focuses directly on this thread
}

type focusArea int

const (
	focusSidebar focusArea = iota
	focusTimeline
	focusThread
	focusComposer
)

type modalKind int

const (
	modalNone modalKind = iota
	modalSwitcher
	modalSearch
	modalReact
	modalUpload
	modalHelp
	modalConfirmDelete
	modalConfirmQuit
	modalSectionEditor
	modalImagePreview
	modalSettings
	modalZen
	modalMove
)

// sidebarRow is either a section header or a selectable channel/thread entry.
type sidebarRow struct {
	activity   sidebarActivity
	section    string
	sectionKey string
	channel    *store.Channel
	thread     *store.UnreadThread
}

func (r sidebarRow) isSelectable() bool {
	return r.channel != nil || r.thread != nil
}

type navLocation struct {
	teamID      string
	channelID   string
	displayName string
	threadOpen  bool
	threadTS    string
}

// searchJump records a search hit to highlight after its channel (and, for
// thread replies, its thread) finishes loading.
// messageTarget pins the message a modal acts on when it opens, because live updates can move
// the timeline selection before the user confirms.
type messageTarget struct {
	teamID    string
	channelID string
	ts        string
	author    string
	preview   string
}

type searchJump struct {
	teamID    string
	channelID string
	ts        string // the hit itself
	parentTS  string // top-level message to select in the timeline
	inThread  bool   // hit is a thread reply: open the thread and select it there
}

func newSearchJump(hit store.Message) *searchJump {
	j := &searchJump{teamID: hit.TeamID, channelID: hit.ChannelID, ts: hit.TS, parentTS: hit.TS}
	if hit.ThreadTS != "" && hit.ThreadTS != hit.TS && hit.Subtype != "thread_broadcast" {
		j.parentTS = hit.ThreadTS
		j.inThread = true
	}
	return j
}

func indexOfTS(msgs []store.Message, ts string) int {
	for i := range msgs {
		if msgs[i].TS == ts {
			return i
		}
	}
	return -1
}

// Tea messages for async RPC results & live daemon events.
type (
	bootstrapMsg struct {
		teamID        string
		status        rpc.StatusResult
		cfg           config.Config
		hasCfg        bool
		sections      map[string]rpc.SectionLayout
		channels      []store.Channel
		users         []store.User
		presence      map[string]string
		emojis        []store.CustomEmoji
		inbox         []store.InboxItem
		unreadThreads []store.UnreadThread
		drafts        []store.Draft
		err           error
	}
	presenceLoadedMsg struct {
		teamID   string
		presence map[string]string
	}
	messagesLoadedMsg struct {
		channel  store.Channel
		messages []store.Message
		from     string // ts the messages are complete from; empty means the first one
		err      error
	}
	threadLoadedMsg struct {
		channel  store.Channel
		threadTS string
		messages []store.Message
		err      error
	}
	searchResultsMsg struct {
		seq              uint64
		query            string
		mode             string
		remote           bool
		results          []store.Message
		semanticProvider string
		indexedCount     int
		totalCount       int
		semanticNote     string
		err              error
	}
	permalinkMsg    string
	actionResultMsg struct {
		status         string
		statusRendered bool
		err            error
		reload         bool
		reInbox        bool
		undelivered    *failedSend // set for sends: where the content goes back to on failure
	}
	daemonEventMsg struct {
		ev rpc.Event
	}
	daemonDisconnectedMsg  struct{}
	daemonReconnectTickMsg struct{}
	selfUpdateResultMsg    struct {
		res updater.Result
		err error
	}
	clearStatusMsg struct {
		seq uint64
	}
	clearErrMsg struct {
		seq uint64
	}
	clearTypingMsg struct {
		seq uint64
	}
	editorFinishedMsg struct {
		text string
		err  error
	}
	kittyPreviewMsg struct {
		name string
		path string
		img  image.Image
		cols int
		rows int
		err  error
	}
	inlineImageReadyMsg struct {
		key  string
		img  image.Image
		path string
		cols int
		rows int
		err  error
	}
	clipboardImageMsg struct {
		key  string // conversation the screenshot was pasted in
		path string
		err  error
	}
	customEmojiReadyMsg struct {
		teamID string
		name   string
		txSeq  string
		grid   string
		err    error
	}
	avatarReadyMsg struct {
		url string
		img image.Image
		err error
	}
)

type avatarState struct {
	img     image.Image
	loading bool
	err     error
}

type inlineImageState struct {
	key     string
	img     image.Image
	path    string
	cols    int
	rows    int
	loading bool
	err     error
}

type clickRect struct {
	x1, y1, x2, y2 int
	idx            int
}

type msgLineMeta struct {
	copyRow      *cellSpan
	line         string
	msgIdx       int
	isThreadHint bool
	isDivider    bool
	avatarURL    string
	imgKey       string
	imgRow       int
	imgCols      int
	imgRows      int
}

type msgEntrySpan struct {
	msgIdx int
	ts     string
	start  int
	end    int
}

type msgListCache struct {
	valid    bool
	rev      uint64
	width    int
	lastRead string
	drawer   drawerLayout
	flat     []msgLineMeta
	spans    []msgEntrySpan
	anchor   scrollAnchor // position the next render keeps in place
}

type Model struct {
	opts   Options
	client interface {
		Call(context.Context, string, any, any) error
		Subscribe(context.Context) (<-chan rpc.Event, error)
	}
	styles     themeStyles
	pendingESC bytes.Buffer // Zero-width OSC/Kitty APC sequences flushed atomically inside View()
	tracker    *rex.StatusTracker

	ctx    context.Context
	cancel context.CancelFunc
	events <-chan rpc.Event

	width  int
	height int

	popoutMode   bool
	sidebarShown bool
	unreadsOnly  bool
	focus        focusArea
	modal        modalKind
	move         movePicker
	moved        *store.Channel

	workspaces           []rpc.WorkspaceStatus
	sidebarAliases       map[string]string // secondary login -> sidebar layout owner
	activeTeam           string            // "" means all workspaces
	sections             map[string]rpc.SectionLayout
	channels             []store.Channel
	channelByID          map[string]store.Channel
	userByID             map[string]store.User
	presenceByUser       map[string]string
	inbox                []store.InboxItem
	unreadThreads        []store.UnreadThread
	unreadThreadByKey    map[string]store.UnreadThread
	draftsByKey          map[string]store.Draft
	collapsedSections    map[string]bool
	pendingSidebarReveal bool
	revealActive         bool // Keep an explicitly opened conversation visible through section filters.
	sidebarFilter        textinput.Model
	sidebarFiltering     bool

	sidebarRows          []sidebarRow
	sidebarHeader        string // focused header key, empty when a conversation or thread has focus
	sidebarIdx           int    // index into selectable channels in sidebarRows
	sidebarScroll        int    // first visible row index in sidebarRows
	sidebarMaxRows       int    // last rendered viewport row capacity for sidebarRows
	activeChan           *store.Channel
	messages             []store.Message
	msgIdx               int
	timelineScroll       int  // top visible line in flattened timeline; -1 pins to bottom
	timelineManualScroll bool // true when user scrolled with mouse wheel; cleared on j/k/click
	timelineMaxScroll    int  // cached max scroll offset from last frame
	timelineCache        msgListCache
	older                olderHistory
	threadOpen           bool
	threadTS             string
	threadMsgs           []store.Message
	threadIdx            int
	threadScroll         int // top visible line in flattened thread; -1 pins to bottom
	threadManualScroll   bool
	threadMaxScroll      int
	threadCache          msgListCache
	msgCacheRev          uint64
	lastWheelTime        time.Time
	editingTS            string
	unsent               map[string]unsentMessage // composer content kept per conversation
	composerLoaded       string                   // draft text last loaded into the composer
	deleteTarget         *messageTarget           // message the open delete confirmation applies to
	drawer               *reactionDrawer
	reactTarget          *messageTarget // message the open reaction picker applies to
	pendingFiles         []string

	inlineImages    map[string]*inlineImageState
	avatars         map[string]*avatarState
	emojiImgLoading map[string]bool
	nextImageID     uint32
	refreshedChans  map[string]bool

	composer               textarea.Model
	vim                    vimComposer
	copyKey                string
	copyAction             string
	copyActionKeys         []string
	copyMode               transcriptCopy
	sectionEditor          sectionEditor
	modalInput             textinput.Model
	switcherIdx            int
	searchRes              []store.Message
	searchIdx              int
	searchScroll           int
	searchMode             string // "hybrid" | "local" | "semantic" | "remote"
	searchRem              bool
	searchSeq              uint64
	searchLoading          bool
	searchLastQuery        string
	searchSemanticProvider string
	searchIndexedCount     int
	searchTotalCount       int
	searchSemanticNote     string
	navBack                []navLocation
	navForward             []navLocation
	pendingJump            *searchJump // search hit to select once its channel/thread loads
	emojiCatalog           []EmojiEntry
	emojiIdx               int
	emojiForInsert         bool // true: insert into composer; false: react to selected message

	// Zen / Focus Mode state
	zenActive bool
	zenUntil  int64
	zenIdx    int

	// Priority Triage Queue (Superhuman / Linear style rapid review)
	triageMode          bool
	triageReplyFocus    bool
	triageLoading       bool
	triageItems         []store.TriageItem
	triageIdx           int
	triageScroll        int
	triageCleared       int
	triageReplied       int
	triageAcked         int
	triageSwept         int
	triageHitY          map[int]int
	triagePreviewKey    string
	triagePreviewChan   *store.Channel
	triagePreviewMsgs   []store.Message
	triagePreviewScroll int
	triagePreviewMax    int
	triagePreviewCache  msgListCache

	statusLine         string
	statusSeq          uint64
	collapseErr        error
	errLine            string
	errSeq             uint64
	typingNotice       string
	typingChanID       string
	typingUserID       string
	typingSeq          uint64
	daemonVersion      string
	latestVersion      string
	updateURL          string
	acActive           bool
	acTrigger          byte
	acStart            int
	acItems            []acCandidate
	acIdx              int
	acDismissedAt      int
	acDismissedTrigger byte
	composerWireMap    map[string]string
	composerWireCounts map[string]int
	cfg                config.Config
	cfgLoaded          bool
	svcInfo            service.Info
	settingsIdx        int
	settingsMutedView  bool
	settingsMutedIdx   int
	sel                textSelection
	lastScreenLines    []string
	previewName        string
	previewPath        string
	previewImg         image.Image
	previewCols        int
	previewRows        int
	frameImages        []tea.Image

	// Exact screen hit-boxes recorded during View() for click accuracy.
	sidebarSettingsRect clickRect
	sidebarTabUnreads   clickRect
	sidebarTabAll       clickRect
	sidebarFilterRect   clickRect
	sidebarSectionHits  map[int]string // screen Y -> sectionKey
	sidebarHitY         map[int]int    // screen Y -> selectable sidebarIdx
	timelineHitY        map[int]int    // screen Y -> m.messages index
	timelineThreadY     map[int]int    // screen Y -> m.messages index (thread reply hint line)
	threadHitY          map[int]int    // screen Y -> m.threadMsgs index
	timelineRect        clickRect
	threadRect          clickRect
	composerRect        clickRect
	threadCloseRect     clickRect
	modalBoxRect        clickRect
	modalItemHits       []clickRect
	lastClickTime       time.Time
	lastClickMsgIdx     int
}

// NewModel builds the Bubble Tea model for slack-rex.
func NewModel(opts Options) *Model {
	ctx, cancel := context.WithCancel(context.Background())

	ta := textarea.New()
	ta.Placeholder = "Message…"
	ta.Prompt = ""
	ta.ShowLineNumbers = false
	ta.EndOfBufferCharacter = ' '
	ta.SetVirtualCursor(true)
	ta.SetHeight(2)
	ta.CharLimit = 8000
	taStyles := textarea.DefaultDarkStyles()
	taStyles.Focused.Base = lipgloss.NewStyle()
	taStyles.Focused.CursorLine = lipgloss.NewStyle()
	taStyles.Focused.EndOfBuffer = lipgloss.NewStyle()
	taStyles.Focused.Placeholder = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	taStyles.Focused.Prompt = lipgloss.NewStyle()
	taStyles.Focused.Text = lipgloss.NewStyle()
	taStyles.Blurred.Base = lipgloss.NewStyle()
	taStyles.Blurred.CursorLine = lipgloss.NewStyle()
	taStyles.Blurred.EndOfBuffer = lipgloss.NewStyle()
	taStyles.Blurred.Placeholder = lipgloss.NewStyle().Foreground(lipgloss.Color("8"))
	taStyles.Blurred.Prompt = lipgloss.NewStyle()
	taStyles.Blurred.Text = lipgloss.NewStyle().Foreground(lipgloss.Color("7"))
	ta.SetStyles(taStyles)

	mi := textinput.New()
	mi.SetVirtualCursor(true)
	mi.CharLimit = 256

	sf := textinput.New()
	sf.Prompt = ""
	sf.Placeholder = "Filter conversations…"
	sf.SetVirtualCursor(true)
	sf.CharLimit = 80

	popout := opts.Channel != ""
	initialFocus := focusSidebar
	if popout {
		initialFocus = focusTimeline
	}

	m := &Model{
		opts:               opts,
		client:             rpc.NewClient(opts.SocketPath),
		styles:             defaultStyles(),
		ctx:                ctx,
		cancel:             cancel,
		popoutMode:         popout,
		sidebarShown:       !popout,
		unreadsOnly:        true, // Focus on unread DMs & channels by default; press `u` to toggle All
		cfg:                config.DefaultConfig(),
		focus:              initialFocus,
		activeTeam:         opts.TeamID,
		channelByID:        make(map[string]store.Channel),
		userByID:           make(map[string]store.User),
		presenceByUser:     make(map[string]string),
		unreadThreadByKey:  make(map[string]store.UnreadThread),
		draftsByKey:        make(map[string]store.Draft),
		unsent:             make(map[string]unsentMessage),
		collapsedSections:  loadCollapsedSections(opts.CollapsePath),
		sidebarFilter:      sf,
		acDismissedAt:      -1,
		composerWireMap:    make(map[string]string),
		composerWireCounts: make(map[string]int),
		inlineImages:       make(map[string]*inlineImageState),
		avatars:            make(map[string]*avatarState),
		emojiImgLoading:    make(map[string]bool),
		nextImageID:        10000,
		refreshedChans:     make(map[string]bool),
		timelineScroll:     -1,
		threadScroll:       -1,
		sidebarHitY:        make(map[int]int),
		sidebarSectionHits: make(map[int]string),
		timelineHitY:       make(map[int]int),
		timelineThreadY:    make(map[int]int),
		threadHitY:         make(map[int]int),
		composer:           ta,
		modalInput:         mi,
		emojiCatalog:       BuildEmojiCatalog(nil),
		statusLine:         "Connecting to slack-rex daemon…",
	}
	// Route all OSC 7501 emissions into pendingESC so Bubble Tea's renderer stays 100% synchronized.
	m.tracker = rex.NewStatusTracker(&m.pendingESC)
	if opts.ThreadTS != "" {
		m.threadOpen = true
		m.threadTS = opts.ThreadTS
	}
	return m
}

// Close cleans up subscriptions and optional Rex OSC 7501/7577 records (called after tea.Program exits).
func (m *Model) Close() {
	m.cancel()
	if rex.InRex() {
		cleanup := rex.NewStatusTracker(os.Stdout)
		cleanup.ClearAll()
		rex.EmitResumeClear(os.Stdout)
	}
	if rex.SupportsKittyPlaceholders() {
		fmt.Fprint(os.Stdout, rex.DeleteAllKittyImages())
	}
}

func (m *Model) Init() tea.Cmd {
	return tea.Batch(
		m.loadBootstrapCmd(m.activeTeam),
		m.subscribeDaemonCmd(),
	)
}

func (m *Model) flushESCCmd() tea.Cmd {
	if m.pendingESC.Len() == 0 {
		return nil
	}
	seq := m.pendingESC.String()
	m.pendingESC.Reset()
	return tea.Raw(seq)
}

func (m *Model) programResume() *tea.ProgramResume {
	if !rex.InRex() {
		return nil
	}
	bin, err := os.Executable()
	if err != nil {
		bin = "slack-rex"
	}
	argv := []string{bin, "tui"}
	if m.opts.TeamID != "" {
		argv = append(argv, "--team", m.opts.TeamID)
	}
	if m.opts.Channel != "" {
		argv = append(argv, "--channel", m.opts.Channel)
	} else if m.activeChan != nil && m.popoutMode {
		argv = append(argv, "--channel", m.activeChan.ID)
	}
	if m.threadTS != "" && m.popoutMode {
		argv = append(argv, "--thread", m.threadTS)
	}
	cwd, _ := os.Getwd()
	return &tea.ProgramResume{Args: argv, Dir: cwd}
}

func (m *Model) windowTitle() string {
	if m.popoutMode && m.activeChan != nil {
		title := sanitizeTerminalText(m.activeChan.DisplayName)
		if m.threadTS != "" {
			title += " (thread)"
		}
		return title
	}
	unreadN := m.unreadChannelCount()
	prefix := "Slack"
	if unreadN > 0 {
		prefix = fmt.Sprintf("Slack (%d)", unreadN)
	}
	if m.activeChan != nil {
		return prefix + " · " + sanitizeTerminalText(m.activeChan.DisplayName)
	}
	return prefix
}

func (m *Model) loadBootstrapCmd(team string) tea.Cmd {
	client, parent := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, 10*time.Second)
		defer cancel()

		var st rpc.StatusResult
		if err := client.Call(ctx, "status", nil, &st); err != nil {
			return bootstrapMsg{teamID: team, err: err}
		}
		var chans []store.Channel
		_ = client.Call(ctx, "channels", rpc.ChannelsParams{TeamID: team}, &chans)
		var sections map[string]rpc.SectionLayout
		_ = client.Call(ctx, "sections", rpc.SectionsParams{TeamID: team}, &sections)
		var users []store.User
		_ = client.Call(ctx, "users", rpc.UsersParams{TeamID: team}, &users)
		var presence map[string]string
		_ = client.Call(ctx, "presence", rpc.UsersParams{TeamID: team}, &presence)
		var emojis []store.CustomEmoji
		_ = client.Call(ctx, "emojis", rpc.UsersParams{TeamID: team}, &emojis)
		var inbox []store.InboxItem
		_ = client.Call(ctx, "inbox", rpc.InboxParams{TeamID: team}, &inbox)
		var unreadThreads []store.UnreadThread
		_ = client.Call(ctx, "unread_threads", rpc.InboxParams{TeamID: team}, &unreadThreads)
		var drafts []store.Draft
		_ = client.Call(ctx, "draft_list", rpc.ChannelsParams{TeamID: team}, &drafts)
		cfg := config.DefaultConfig()
		hasCfg := client.Call(ctx, "config_get", nil, &cfg) == nil

		return bootstrapMsg{
			teamID:        team,
			status:        st,
			cfg:           cfg,
			hasCfg:        hasCfg,
			sections:      sections,
			channels:      chans,
			users:         users,
			presence:      presence,
			emojis:        emojis,
			inbox:         inbox,
			unreadThreads: unreadThreads,
			drafts:        drafts,
		}
	}
}

func (m *Model) loadPresenceCmd(team string) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 5*time.Second)
		defer cancel()
		var presence map[string]string
		if err := m.client.Call(ctx, "presence", rpc.UsersParams{TeamID: team}, &presence); err != nil {
			return nil
		}
		return presenceLoadedMsg{teamID: team, presence: presence}
	}
}

func (m *Model) setStatus(text string) tea.Cmd {
	return m.setStatusRendered(sanitizeTerminalText(text))
}

func (m *Model) setStatusRendered(rendered string) tea.Cmd {
	m.copyMode.prefix = false
	m.statusLine = rendered
	m.statusSeq++
	if rendered == "" {
		return nil
	}
	seq := m.statusSeq
	return tea.Tick(4*time.Second, func(time.Time) tea.Msg {
		return clearStatusMsg{seq: seq}
	})
}

func (m *Model) setError(text string) tea.Cmd {
	m.errLine = sanitizeTerminalText(text)
	m.errSeq++
	if text == "" {
		return nil
	}
	seq := m.errSeq
	return tea.Tick(6*time.Second, func(time.Time) tea.Msg {
		return clearErrMsg{seq: seq}
	})
}

func (m *Model) yankTextCmd(text, label string) tea.Cmd {
	if strings.TrimSpace(text) == "" {
		return m.setStatus("Nothing to copy")
	}
	osc52 := rex.EncodeOSC52(text)
	copyLocalCmd := func() tea.Msg {
		_, _ = rex.CopyClipboard(text)
		return nil
	}
	return tea.Batch(tea.Raw(osc52), copyLocalCmd, m.setStatus("📋 Copied "+label))
}

func (m *Model) subscribeDaemonCmd() tea.Cmd {
	return func() tea.Msg {
		ch, err := m.client.Subscribe(m.ctx)
		if err != nil {
			if m.ctx.Err() != nil {
				return nil
			}
			return daemonDisconnectedMsg{}
		}
		m.events = ch
		ev, ok := <-ch
		if !ok {
			if m.ctx.Err() != nil {
				return nil
			}
			return daemonDisconnectedMsg{}
		}
		return daemonEventMsg{ev: ev}
	}
}

func (m *Model) waitNextEventCmd() tea.Cmd {
	if m.events == nil {
		return nil
	}
	return func() tea.Msg {
		ev, ok := <-m.events
		if !ok {
			if m.ctx.Err() != nil {
				return nil
			}
			return daemonDisconnectedMsg{}
		}
		return daemonEventMsg{ev: ev}
	}
}

func (m *Model) selfUpdateCmd() tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 60*time.Second)
		defer cancel()
		res, err := updater.Apply(ctx, updater.Options{})
		if err != nil {
			return selfUpdateResultMsg{res: res, err: err}
		}
		if res.Updated {
			// Restart OS service if installed; otherwise ask the running daemon to exit so it restarts cleanly.
			if rerr := service.Restart(); rerr != nil {
				_ = m.client.Call(ctx, "shutdown", nil, nil)
			}
		}
		return selfUpdateResultMsg{res: res}
	}
}

// isActiveChannel reports whether (teamID, channelID) is the conversation the composer targets.
// An empty team matches any workspace, since callers may not know it yet.
func (m *Model) isActiveChannel(teamID, channelID string) bool {
	return m.activeChan != nil && m.activeChan.ID == channelID &&
		(teamID == "" || m.activeChan.TeamID == "" || m.activeChan.TeamID == teamID)
}

// openConversation makes ch (and optionally one of its threads) the composer's destination.
// Only explicit navigation may call this: async load results must never change the
// destination, or a late response could redirect a message the user is typing.
func (m *Model) openConversation(ch store.Channel, threadTS string) {
	if m.activeKey() != conversationKey(ch.TeamID, ch.ID, threadTS) {
		m.copyMode = transcriptCopy{}
	}
	// Unsent text and staged files stay with the conversation they were meant for.
	m.stashComposer()
	m.activeChan = &ch
	m.threadOpen = threadTS != ""
	m.threadTS = threadTS
	if strings.TrimSpace(m.sidebarFilter.Value()) != "" {
		// Search spans the full hierarchy, including read and muted destinations.
		m.sidebarFilter.SetValue("")
		m.sidebarFilter.Blur()
		m.sidebarFiltering = false
		m.unreadsOnly = false
	}
	m.revealSidebarDestination()
	if m.threadOpen {
		m.setFocus(focusThread)
	} else {
		m.setFocus(focusTimeline)
	}
	m.resizeComposer()
	// Swap composer text right away so the previous conversation's text can't be sent here
	// while history is still loading.
	m.loadDraftIntoComposer()
}

// closeThread returns to the channel, leaving any unsent reply with the thread.
func (m *Model) closeThread() {
	if m.activeChan != nil {
		m.openConversation(*m.activeChan, "")
	} else {
		m.threadOpen = false
		m.threadTS = ""
		m.setFocus(focusTimeline)
		m.resizeComposer()
	}
	m.threadScroll = -1
	m.threadManualScroll = false
}

// channelFor returns the cached channel, or a placeholder until its history loads.
func (m *Model) channelFor(teamID, channelID, displayName string) store.Channel {
	if ch, ok := m.channelByID[channelID]; ok && (teamID == "" || ch.TeamID == teamID) {
		return ch
	}
	if displayName == "" {
		displayName = channelID
	}
	return store.Channel{TeamID: teamID, ID: channelID, DisplayName: displayName}
}

func (m *Model) loadMessagesCmd(teamID, channel string, refresh bool) tea.Cmd {
	return m.fetchMessagesCmd(teamID, channel, refresh, "")
}

// loadMessagesAroundCmd loads a channel with enough history to include aroundTS.
func (m *Model) loadMessagesAroundCmd(teamID, channel, aroundTS string) tea.Cmd {
	return m.fetchMessagesCmd(teamID, channel, false, aroundTS)
}

func (m *Model) fetchMessagesCmd(teamID, channel string, refresh bool, around string) tea.Cmd {
	// Refresh once per TUI session so freshly upgraded Block Kit / attachment fields populate.
	key := teamID + "/" + channel
	if !refresh && !m.refreshedChans[key] {
		refresh = true
	}
	m.refreshedChans[key] = true
	// Keep a timeline that was widened (e.g. by jumping to a search hit) from
	// shrinking back to the newest page on reload.
	limit, through := 60, ""
	if len(m.messages) > limit && m.messages[0].TeamID == teamID && m.messages[0].ChannelID == channel {
		limit = min(len(m.messages), reloadPageSize)
		if m.timelineScroll >= 0 {
			through = m.messages[0].TS // the user is reading back, so keep all of it
		}
	}
	client, parent := m.client, m.ctx
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(parent, 12*time.Second)
		defer cancel()
		var res rpc.MessagesResult
		from := ""
		err := client.Call(ctx, "messages", rpc.MessagesParams{
			TeamID:  teamID,
			Channel: channel,
			Limit:   limit,
			Refresh: refresh,
			Around:  around,
		}, &res)
		if err != nil {
			// Keep the requested channel so stale failures can be told apart from current ones.
			res.Channel = store.Channel{TeamID: teamID, ID: channel}
		} else if through != "" {
			res.Messages, from = extendBack(ctx, client.Call, res.Channel, res.Messages, through)
		}
		return messagesLoadedMsg{channel: res.Channel, messages: res.Messages, from: from, err: err}
	}
}

func (m *Model) loadThreadCmd(teamID, channel, threadTS string, refresh bool) tea.Cmd {
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(m.ctx, 12*time.Second)
		defer cancel()
		var res rpc.MessagesResult
		err := m.client.Call(ctx, "thread", rpc.ThreadParams{
			TeamID:   teamID,
			Channel:  channel,
			ThreadTS: threadTS,
			Refresh:  refresh,
		}, &res)
		if err != nil {
			res.Channel = store.Channel{TeamID: teamID, ID: channel}
		}
		return threadLoadedMsg{channel: res.Channel, threadTS: threadTS, messages: res.Messages, err: err}
	}
}

func (m *Model) selectableSidebarCount() int {
	n := 0
	for _, r := range m.sidebarRows {
		if r.isSelectable() {
			n++
		}
	}
	return n
}

func (m *Model) selectedSidebarRow() *sidebarRow {
	if i := m.sidebarCursorRow(); i >= 0 {
		return &m.sidebarRows[i]
	}
	return nil
}

func (m *Model) selectedSidebarChannel() *store.Channel {
	row := m.selectedSidebarRow()
	if row == nil {
		return nil
	}
	if row.channel != nil {
		return row.channel
	}
	if row.thread != nil {
		ch := m.threadParent(*row.thread)
		return &ch
	}
	return nil
}

func (m *Model) markThreadReadCmd(th store.UnreadThread) tea.Cmd {
	key := th.TeamID + "/" + th.ChannelID + "/" + th.ThreadTS
	if m.unreadThreadByKey != nil {
		delete(m.unreadThreadByKey, key)
	}
	filtered := m.unreadThreads[:0]
	for _, existing := range m.unreadThreads {
		if existing.TeamID == th.TeamID && existing.ChannelID == th.ChannelID && existing.ThreadTS == th.ThreadTS {
			continue
		}
		filtered = append(filtered, existing)
	}
	m.unreadThreads = filtered
	m.rebuildSidebarRows()
	m.msgCacheRev++
	label := th.ChannelName
	if label == "" {
		label = "#" + th.ChannelID
	}
	statusCmd := m.setStatus("Marked thread in " + label + " read")
	if m.client == nil {
		return statusCmd
	}
	readTS := th.LatestReply
	if readTS == "" {
		readTS = th.ThreadTS
	}
	return tea.Batch(statusCmd, func() tea.Msg {
		err := m.client.Call(m.ctx, "mark_thread_read", rpc.MarkThreadReadParams{
			TeamID:   th.TeamID,
			Channel:  th.ChannelID,
			ThreadTS: th.ThreadTS,
			TS:       readTS,
		}, nil)
		return actionResultMsg{status: "Marked thread in " + label + " read", err: err, reInbox: true}
	})
}

// Shared conversations can have the same channel ID in several workspaces.
func (m *Model) threadParent(th store.UnreadThread) store.Channel {
	if ch, ok := m.channelByID[th.ChannelID]; ok {
		if ch.TeamID == th.TeamID {
			return ch
		}
		for _, c := range m.channels {
			if c.TeamID == th.TeamID && c.ID == th.ChannelID {
				return c
			}
		}
	}
	return store.Channel{TeamID: th.TeamID, ID: th.ChannelID, TeamName: th.TeamName, DisplayName: th.ChannelName, Kind: th.ChannelKind}
}

func (m *Model) openUnreadThread(th store.UnreadThread) tea.Cmd {
	ch := m.threadParent(th)
	if !m.isActiveChannel(ch.TeamID, ch.ID) || !m.threadOpen || m.threadTS != th.ThreadTS {
		m.pushNavHistory()
		m.timelineScroll = -1
		m.timelineManualScroll = false
	}
	m.openConversation(ch, th.ThreadTS)
	m.threadScroll = -1
	m.threadManualScroll = false
	markCmd := m.markThreadReadCmd(th)
	if m.client == nil {
		return markCmd
	}
	return tea.Batch(
		m.loadMessagesCmd(ch.TeamID, ch.ID, false),
		m.loadThreadCmd(ch.TeamID, ch.ID, th.ThreadTS, true),
		markCmd,
	)
}

func (m *Model) activateSelectedSidebarRow() tea.Cmd {
	row := m.selectedSidebarRow()
	if row == nil {
		return nil
	}
	if row.section != "" {
		m.toggleSidebarSection(row.sectionKey)
		return nil
	}
	if row.thread != nil {
		return m.openUnreadThread(*row.thread)
	}
	if row.channel != nil {
		ch := *row.channel
		if !m.isActiveChannel(ch.TeamID, ch.ID) {
			m.pushNavHistory()
			m.timelineScroll = -1
			m.timelineManualScroll = false
		}
		m.openConversation(ch, "")
		m.threadScroll = -1
		m.threadManualScroll = false
		if m.client == nil {
			return nil
		}
		return m.loadMessagesCmd(ch.TeamID, ch.ID, false)
	}
	return nil
}

func (m *Model) clampSidebarIdx() {
	n := m.selectableSidebarCount()
	if n == 0 {
		m.sidebarIdx = 0
		return
	}
	if m.sidebarIdx < 0 {
		m.sidebarIdx = 0
	}
	if m.sidebarIdx >= n {
		m.sidebarIdx = n - 1
	}
}

func (m *Model) unreadChannelCount() int {
	n := 0
	for _, c := range m.channels {
		_, hasDraft := m.draftsByKey[c.TeamID+"/"+c.ID+"/"]
		if (!c.IsMuted && (c.UnreadCount > 0 || c.MentionCount > 0)) || hasDraft {
			n++
		}
	}
	for _, th := range m.unreadThreads {
		if !th.IsMuted && (th.UnreadCount > 0 || th.MentionCount > 0) {
			n++
		}
	}
	return n
}

func (m *Model) syncOSCStatus() {
	if !rex.InRex() {
		return
	}
	if m.zenActive {
		m.tracker.SyncZen(m.zenUntil)
		return
	}
	if m.popoutMode && m.activeChan != nil {
		var scoped []store.InboxItem
		for _, it := range m.inbox {
			if it.ChannelID == m.activeChan.ID {
				scoped = append(scoped, it)
			}
		}
		m.tracker.Sync(scoped, m.workspaces)
		return
	}
	m.tracker.Sync(m.inbox, m.workspaces)
}

func (m *Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	model, cmd := m.update(msg)
	if t := m.copyMode.active; t != nil && (t.key != m.activeKey() || m.triageMode || m.modal != modalNone) {
		m.copyMode.active = nil
	}
	if m.drawer != nil && !m.drawer.matches(m) {
		m.drawer = nil
	}
	// Navigation and manual collapse can both persist the sidebar layout.
	if err := m.collapseErr; err != nil {
		m.collapseErr = nil
		cmd = tea.Batch(cmd, m.setError("Could not save sidebar preferences: "+err.Error()))
	}
	return model, cmd
}

func (m *Model) update(msg tea.Msg) (tea.Model, tea.Cmd) {
	if t := m.copyMode.active; t != nil {
		switch event := msg.(type) {
		case tea.KeyPressMsg:
			return m, m.transcriptKey(event)
		case tea.PasteMsg:
			if t.action != nil {
				t.action.paste(tea.PasteMsg{Content: sanitizeTerminalText(event.Content)})
			} else if t.searching {
				t.query += sanitizeTerminalText(event.Content)
			}
			return m, nil
		case tea.MouseClickMsg, tea.MouseMotionMsg, tea.MouseReleaseMsg, tea.MouseWheelMsg:
			return m, nil
		}
	}
	switch msg := msg.(type) {
	case selectionPaste:
		if t := m.copyMode.active; t != nil && t.action == msg.prompt {
			t.action.paste(msg.msg)
		}
		return m, nil
	case selectionDone:
		if t := m.copyMode.active; t != nil && t.action == msg.prompt {
			if msg.err != "" {
				t.action.busy, t.action.err = false, msg.err
			} else {
				m.copyMode.active = nil
				return m, m.setStatus("Selection submitted")
			}
		}
		return m, nil
	case sectionEditedMsg:
		return m, m.finishSectionEdit(msg)
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
		if !m.popoutMode {
			m.sidebarShown = msg.Width >= 72
		}
		m.resizeComposer()
		return m, nil

	case tea.MouseWheelMsg:
		return m.handleMouseWheel(msg)

	case tea.MouseClickMsg:
		return m.handleMouseClick(msg)

	case tea.MouseMotionMsg:
		if m.sel.dragging && m.modal == modalNone {
			m.sel.endX = msg.X
			m.sel.endY = msg.Y
			if m.sel.movedEnough() {
				m.sel.active = true
			}
		}
		return m, nil

	case tea.MouseReleaseMsg:
		if m.sel.dragging {
			sel := m.sel
			m.sel = textSelection{}
			if sel.active && m.cfg.CopyOnSelect {
				text := extractSelectedText(m.lastScreenLines, sel)
				if text != "" {
					return m, m.yankTextCmd(text, fmt.Sprintf("%d chars", len([]rune(text))))
				}
			}
		}
		return m, nil

	case clearStatusMsg:
		if msg.seq == m.statusSeq {
			m.statusLine = ""
			m.copyMode.prefix = false
		}
		return m, nil

	case clearTypingMsg:
		if msg.seq == m.typingSeq {
			m.typingNotice = ""
			m.typingChanID = ""
			m.typingUserID = ""
		}
		return m, nil

	case clearErrMsg:
		if msg.seq == m.errSeq {
			m.errLine = ""
		}
		return m, nil

	case settingsLoadedMsg:
		if msg.err == nil {
			m.cfg = msg.cfg
			m.cfgLoaded = true
		}
		m.svcInfo = msg.svc
		return m, nil

	case settingsSavedMsg:
		if msg.err != nil {
			return m, m.setError("Save settings: " + msg.err.Error())
		}
		m.cfg = msg.cfg
		m.cfgLoaded = true
		if msg.status != "" {
			return m, m.setStatus(msg.status)
		}
		return m, nil

	case tea.PasteMsg:
		if m.modal == modalSectionEditor {
			if m.sectionEditor.field == 0 || m.sectionEditor.field == 'd' || m.sectionEditor.options() != nil || m.sectionEditor.saving {
				return m, nil
			}
			var cmd tea.Cmd
			m.modalInput, cmd = m.modalInput.Update(msg)
			return m, cmd
		}
		if files := DetectDroppedFiles(msg.Content); len(files) > 0 {
			if m.triageMode {
				return m, m.setError("Open the conversation (Enter) to attach files")
			}
			m.errLine = ""
			m.attachFiles(m.activeKey(), files...)
			m.statusLine = fmt.Sprintf("📎 Attached %d file(s) — add an optional caption and press Enter to upload", len(m.pendingFiles))
			return m, nil
		}
		if m.modal == modalSwitcher || m.modal == modalSearch || m.modal == modalReact || m.modal == modalUpload {
			var cmd tea.Cmd
			m.modalInput, cmd = m.modalInput.Update(msg)
			return m, cmd
		}
		if m.focus == focusComposer && m.modal == modalNone {
			if m.vim.normal {
				m.vim.remember(snapshotOf(&m.composer))
				m.vim.visual, m.vim.pending = false, ""
			}
			var cmd tea.Cmd
			m.composer, cmd = m.composer.Update(msg)
			return m, cmd
		}
		return m, nil

	case moveResult:
		return m, m.finishMove(msg)
	case bootstrapMsg:
		if msg.err != nil {
			m.errLine = msg.err.Error()
			m.statusLine = "Start daemon with `slack-rex daemon` and press r to retry"
			return m, nil
		}
		if msg.teamID != "" && m.activeTeam != "" && msg.teamID != m.activeTeam {
			return m, nil
		}
		SetActiveEmojiTeam(m.activeTeam)
		m.errLine = ""
		m.workspaces = msg.status.Workspaces
		m.sidebarAliases = nil
		if m.activeTeam == "" && msg.teamID == "" {
			m.sidebarAliases = msg.combineEnterpriseLogins()
		}
		m.daemonVersion = msg.status.Version
		m.latestVersion = msg.status.LatestVersion
		m.updateURL = msg.status.UpdateURL
		m.zenActive = msg.status.ZenActive
		m.zenUntil = msg.status.ZenUntil
		if msg.hasCfg {
			m.cfg = msg.cfg
			if !m.cfgLoaded {
				m.unreadsOnly = msg.cfg.UnreadsOnly
				m.cfgLoaded = true
			}
		}
		m.sections = msg.sections
		m.channels = msg.channels
		m.channelByID = make(map[string]store.Channel, len(msg.channels))
		for _, c := range msg.channels {
			m.channelByID[c.ID] = c
		}
		m.userByID = make(map[string]store.User, len(msg.users))
		for _, u := range msg.users {
			m.userByID[u.ID] = u
		}
		if len(msg.presence) > 0 {
			m.presenceByUser = msg.presence
		}
		m.emojiCatalog = BuildEmojiCatalog(msg.emojis)
		m.inbox = msg.inbox
		m.unreadThreads = msg.unreadThreads
		m.unreadThreadByKey = make(map[string]store.UnreadThread, len(msg.unreadThreads))
		for _, th := range msg.unreadThreads {
			m.unreadThreadByKey[th.TeamID+"/"+th.ChannelID+"/"+th.ThreadTS] = th
		}
		activeDraftKey := ""
		prevActiveDraft := ""
		if m.activeChan != nil {
			activeDraftKey = m.activeKey()
			if prev, ok := m.draftsByKey[activeDraftKey]; ok {
				prevActiveDraft = prev.Text
			}
		}
		m.draftsByKey = make(map[string]store.Draft, len(msg.drafts))
		for _, d := range msg.drafts {
			m.draftsByKey[d.TeamID+"/"+d.ChannelID+"/"+d.ThreadTS] = d
		}
		if m.pendingSidebarReveal && m.activeChan != nil && m.activeChan.TeamID == m.activeTeam {
			m.revealSidebarDestination()
		} else {
			m.rebuildSidebarRows()
		}
		m.msgCacheRev++
		m.syncOSCStatus()
		if m.statusLine == "Connecting to slack-rex daemon…" || m.statusLine == "Reconnecting to slack-rex daemon…" {
			m.statusLine = ""
		}

		var cmds []tea.Cmd
		if escCmd := m.flushESCCmd(); escCmd != nil {
			cmds = append(cmds, escCmd)
		}

		if m.activeChan == nil {
			if m.opts.Channel != "" {
				cmds = append(cmds, m.loadMessagesCmd(m.opts.TeamID, m.opts.Channel, true))
				return m, tea.Batch(cmds...)
			}
			if first := m.selectedSidebarChannel(); first != nil {
				c := *first
				m.activeChan = &c
				m.loadDraftIntoComposer()
				cmds = append(cmds, m.loadMessagesCmd(c.TeamID, c.ID, false))
				return m, tea.Batch(cmds...)
			}
			if len(m.channels) > 0 {
				c := m.channels[0]
				m.activeChan = &c
				m.loadDraftIntoComposer()
				cmds = append(cmds, m.loadMessagesCmd(c.TeamID, c.ID, false))
				return m, tea.Batch(cmds...)
			}
		}
		if m.activeChan != nil {
			if activeDraftKey != "" {
				if d, ok := m.draftsByKey[activeDraftKey]; ok && d.Text != "" && d.Text != prevActiveDraft && strings.TrimSpace(m.composer.Value()) == "" && m.editingTS == "" && !m.triageMode {
					m.setComposerDraft(d.Text)
					cmds = append(cmds, m.setStatus("✎ Agent staged draft — press i to review & Enter to send"))
				}
			}
			if fresh, ok := m.channelByID[m.activeChan.ID]; ok {
				if fresh.LatestTS != "" && (len(m.messages) == 0 || m.messages[len(m.messages)-1].TS < fresh.LatestTS) {
					cmds = append(cmds, m.loadMessagesCmd(fresh.TeamID, fresh.ID, false))
				}
			}
			if len(m.messages) > 0 {
				if avCmd := m.queueAvatarsCmd(m.activeChan.TeamID, m.messages); avCmd != nil {
					cmds = append(cmds, avCmd)
				}
			}
		}
		return m, tea.Batch(cmds...)

	case messagesLoadedMsg:
		if m.activeChan != nil && !m.isActiveChannel(msg.channel.TeamID, msg.channel.ID) {
			return m, nil // late response for a channel the user has already left
		}
		if msg.err != nil {
			m.errLine = msg.err.Error()
			m.pendingJump = nil
			return m, nil
		}
		m.errLine = ""
		ch := msg.channel
		// Whether the timeline already shows this channel (vs. the one we just left).
		sameChan := m.activeChan != nil && (len(m.messages) == 0 || m.messages[0].ChannelID == "" ||
			(m.messages[0].ChannelID == ch.ID && (m.messages[0].TeamID == "" || m.messages[0].TeamID == ch.TeamID)))
		if !sameChan && m.typingChanID != ch.ID {
			m.typingNotice = ""
			m.typingChanID = ""
			m.typingUserID = ""
		}
		wasAtBottom := !sameChan || m.timelineScroll < 0
		prevSelTS := ""
		if sameChan && len(m.messages) > 0 && m.messages[0].ChannelID == ch.ID && m.msgIdx >= 0 && m.msgIdx < len(m.messages) {
			prevSelTS = m.messages[m.msgIdx].TS
		}
		m.activeChan = &ch
		if sameChan && !wasAtBottom {
			msg.messages = joinOlder(m.messages, msg.messages, msg.from)
		}
		m.messages = msg.messages
		m.msgCacheRev++
		var jump *searchJump
		if j := m.pendingJump; j != nil && j.teamID == ch.TeamID && j.channelID == ch.ID {
			jump = j
			if !j.inThread {
				m.pendingJump = nil
			}
		}
		jumpIdx := -1
		if jump != nil {
			jumpIdx = indexOfTS(m.messages, jump.parentTS)
			if jumpIdx < 0 {
				m.statusLine = "Search result is not in the loaded history"
			}
		}
		if len(m.messages) == 0 {
			m.msgIdx = 0
			m.timelineScroll = -1
			m.timelineManualScroll = false
		} else if jumpIdx >= 0 {
			m.msgIdx = jumpIdx
			// Non-negative scroll so the view anchors on the hit instead of
			// following the newest message; rendering scrolls it into view.
			m.timelineScroll = 0
			m.timelineManualScroll = false
		} else if m.threadOpen && m.threadTS != "" {
			// Highlight the parent message of the open thread if it's in the loaded timeline.
			found := false
			for i, item := range m.messages {
				if item.TS == m.threadTS {
					m.msgIdx = i
					found = true
					break
				}
			}
			if !found && (wasAtBottom || m.msgIdx >= len(m.messages)) {
				m.msgIdx = len(m.messages) - 1
				m.timelineScroll = -1
				m.timelineManualScroll = false
			}
		} else if wasAtBottom || m.msgIdx >= len(m.messages) {
			m.msgIdx = len(m.messages) - 1
			m.timelineScroll = -1
			m.timelineManualScroll = false
		} else if prevSelTS != "" {
			if idx := indexOfTS(m.messages, prevSelTS); idx >= 0 {
				m.msgIdx = idx
			}
		}
		m.loadDraftIntoComposer()
		m.syncOSCStatus()
		var cmds []tea.Cmd
		if escCmd := m.flushESCCmd(); escCmd != nil {
			cmds = append(cmds, escCmd)
		}
		if imgCmd := m.queueInlineImagesCmd(ch.TeamID, m.messages); imgCmd != nil {
			cmds = append(cmds, imgCmd)
		}
		if avCmd := m.queueAvatarsCmd(ch.TeamID, m.messages); avCmd != nil {
			cmds = append(cmds, avCmd)
		}
		if emoCmd := m.queueMessageCustomEmojisCmd(ch.TeamID, m.messages); emoCmd != nil {
			cmds = append(cmds, emoCmd)
		}
		if jump != nil && jump.inThread {
			cmds = append(cmds, m.loadThreadCmd(ch.TeamID, ch.ID, jump.parentTS, false))
		} else if m.threadOpen && m.threadTS != "" {
			cmds = append(cmds, m.loadThreadCmd(ch.TeamID, ch.ID, m.threadTS, true))
		}
		return m, tea.Batch(cmds...)

	case olderMessagesMsg:
		return m, m.addOlderMessages(msg)

	case threadLoadedMsg:
		if !m.threadOpen || m.threadTS != msg.threadTS || (m.activeChan != nil && !m.isActiveChannel(msg.channel.TeamID, msg.channel.ID)) {
			return m, nil // late response for a thread the user has closed or left
		}
		if msg.err != nil {
			m.errLine = msg.err.Error()
			m.pendingJump = nil
			return m, nil
		}
		wasAtBottom := m.threadScroll < 0
		m.threadMsgs = msg.messages
		m.msgCacheRev++
		if len(m.threadMsgs) == 0 {
			m.threadIdx = 0
			m.threadScroll = -1
			m.threadManualScroll = false
		} else if wasAtBottom || m.threadIdx >= len(m.threadMsgs) {
			m.threadIdx = len(m.threadMsgs) - 1
			m.threadScroll = -1
			m.threadManualScroll = false
		}
		if j := m.pendingJump; j != nil && j.inThread && j.teamID == msg.channel.TeamID && j.channelID == msg.channel.ID && j.parentTS == msg.threadTS {
			m.pendingJump = nil
			if idx := indexOfTS(m.threadMsgs, j.ts); idx >= 0 {
				m.threadIdx = idx
				m.threadScroll = 0
				m.threadManualScroll = false
				m.setFocus(focusThread)
			}
		}
		m.loadDraftIntoComposer()
		m.syncOSCStatus()
		var tCmds []tea.Cmd
		if escCmd := m.flushESCCmd(); escCmd != nil {
			tCmds = append(tCmds, escCmd)
		}
		if imgCmd := m.queueInlineImagesCmd(msg.channel.TeamID, m.threadMsgs); imgCmd != nil {
			tCmds = append(tCmds, imgCmd)
		}
		if avCmd := m.queueAvatarsCmd(msg.channel.TeamID, m.threadMsgs); avCmd != nil {
			tCmds = append(tCmds, avCmd)
		}
		if emoCmd := m.queueMessageCustomEmojisCmd(msg.channel.TeamID, m.threadMsgs); emoCmd != nil {
			tCmds = append(tCmds, emoCmd)
		}
		return m, tea.Batch(tCmds...)

	case searchDebounceMsg:
		if m.modal == modalSearch && msg.seq == m.searchSeq {
			q := strings.TrimSpace(m.modalInput.Value())
			if q != "" {
				return m, m.runSearchCmd(q, m.activeSearchMode(), msg.seq)
			}
		}
		return m, nil

	case searchResultsMsg:
		if msg.seq != 0 && msg.seq != m.searchSeq {
			return m, nil
		}
		m.searchLoading = false
		if msg.err != nil {
			m.errLine = msg.err.Error()
			return m, nil
		}
		m.searchSemanticProvider = msg.semanticProvider
		m.searchIndexedCount = msg.indexedCount
		m.searchTotalCount = msg.totalCount
		m.searchSemanticNote = msg.semanticNote
		if msg.query != "" {
			m.searchRes = msg.results
			m.searchIdx = 0
			m.searchScroll = 0
			m.searchLastQuery = msg.query
		}
		return m, nil

	case agentHandoffReadyMsg:
		return m, m.handleAgentHandoffReady(msg)

	case agentHandoffExitMsg:
		if msg.err != nil {
			return m, tea.Batch(m.loadBootstrapCmd(m.activeTeam), m.setError("Agent exited: "+msg.err.Error()))
		}
		return m, m.loadBootstrapCmd(m.activeTeam)

	case triageLoadedMsg:
		return m, m.handleTriageLoaded(msg)

	case triagePreviewLoadedMsg:
		return m, m.handleTriagePreviewLoaded(msg)

	case zenSetResultMsg:
		return m, m.handleZenSetResult(msg)

	case permalinkMsg:
		return m, m.yankTextCmd(string(msg), "message link")
	case actionResultMsg:
		if msg.err != nil {
			errText := msg.err.Error()
			if msg.undelivered != nil {
				errText = m.handleFailedSend(*msg.undelivered, msg.err)
			}
			return m, m.setError(errText)
		}
		m.errLine = ""
		var cmds []tea.Cmd
		if msg.status != "" {
			if msg.statusRendered {
				cmds = append(cmds, m.setStatusRendered(msg.status))
			} else {
				cmds = append(cmds, m.setStatus(msg.status))
			}
		}
		if msg.reInbox {
			cmds = append(cmds, m.loadBootstrapCmd(m.activeTeam))
		}
		if msg.reload && m.activeChan != nil {
			cmds = append(cmds, m.loadMessagesCmd(m.activeChan.TeamID, m.activeChan.ID, false))
			if m.threadOpen && m.threadTS != "" {
				cmds = append(cmds, m.loadThreadCmd(m.activeChan.TeamID, m.activeChan.ID, m.threadTS, false))
			}
		}
		return m, tea.Batch(cmds...)

	case editorFinishedMsg:
		if msg.err != nil {
			m.errLine = msg.err.Error()
			return m, nil
		}
		m.composer.SetValue(strings.TrimRight(msg.text, "\n"))
		m.setFocus(focusComposer)
		return m, nil

	case kittyPreviewMsg:
		if msg.err != nil {
			m.errLine = msg.err.Error()
			return m, nil
		}
		m.previewName = msg.name
		m.previewPath = msg.path
		m.previewImg = msg.img
		m.previewCols = msg.cols
		m.previewRows = msg.rows
		m.modal = modalImagePreview
		return m, nil

	case inlineImageReadyMsg:
		st := m.inlineImages[msg.key]
		if st == nil {
			st = &inlineImageState{key: msg.key}
			m.inlineImages[msg.key] = st
		}
		st.loading = false
		if msg.err != nil {
			st.err = msg.err
			return m, nil
		}
		st.key = msg.key
		st.img = msg.img
		st.path = msg.path
		st.cols = msg.cols
		st.rows = msg.rows
		st.err = nil
		m.msgCacheRev++
		return m, nil

	case clipboardImageMsg:
		if msg.err != nil {
			return m, m.setError(msg.err.Error())
		}
		m.errLine = ""
		if !m.attachFiles(msg.key, msg.path) {
			return m, m.setStatus("📎 Screenshot kept with the conversation you pasted it in")
		}
		return m, m.setStatus(fmt.Sprintf("📎 Screenshot attached from clipboard (%s) — press Enter to upload", filepath.Base(msg.path)))

	case customEmojiReadyMsg:
		delete(m.emojiImgLoading, emojiTeamKey(msg.teamID, msg.name))
		if msg.err == nil && msg.txSeq != "" && msg.grid != "" {
			SetCustomEmojiGlyphForTeam(msg.teamID, msg.name, msg.grid)
			m.msgCacheRev++
			return m, tea.Raw(msg.txSeq)
		}
		return m, nil

	case avatarReadyMsg:
		st := m.avatars[msg.url]
		if st == nil {
			st = &avatarState{}
			m.avatars[msg.url] = st
		}
		st.loading = false
		if msg.err != nil {
			st.err = msg.err
			// Collapse the reserved 3-col avatar slot cleanly on download/decode failure.
			m.msgCacheRev++
			return m, nil
		}
		st.img = msg.img
		st.err = nil
		return m, nil

	case daemonDisconnectedMsg:
		m.events = nil
		if m.statusLine == "" {
			m.statusLine = "Reconnecting to slack-rex daemon…"
		}
		return m, tea.Tick(1500*time.Millisecond, func(time.Time) tea.Msg {
			return daemonReconnectTickMsg{}
		})

	case daemonReconnectTickMsg:
		return m, tea.Batch(m.subscribeDaemonCmd(), m.loadBootstrapCmd(m.activeTeam))

	case selfUpdateResultMsg:
		if msg.err != nil {
			return m, m.setError("Update failed: " + msg.err.Error())
		}
		m.errLine = ""
		if !msg.res.Updated {
			return m, m.setStatus(fmt.Sprintf("Already up to date (%s)", msg.res.CurrentVersion))
		}
		m.latestVersion = ""
		return m, m.setStatus(fmt.Sprintf("Updated to %s & restarted daemon — reopen TUI to load new UI", msg.res.LatestVersion))

	case presenceLoadedMsg:
		if msg.teamID != "" && m.activeTeam != "" && msg.teamID != m.activeTeam {
			return m, nil
		}
		if msg.presence != nil {
			m.presenceByUser = msg.presence
			m.rebuildSidebarRows()
		}
		return m, nil

	case daemonEventMsg:
		var cmds []tea.Cmd
		cmds = append(cmds, m.waitNextEventCmd())
		ev := msg.ev
		switch ev.Type {
		case "presence_changed":
			cmds = append(cmds, m.loadPresenceCmd(m.activeTeam))
		case "connected":
			cmds = append(cmds, m.loadBootstrapCmd(m.activeTeam))
			if m.activeChan != nil {
				cmds = append(cmds, m.loadMessagesCmd(m.activeChan.TeamID, m.activeChan.ID, true))
				if m.threadOpen && m.threadTS != "" {
					cmds = append(cmds, m.loadThreadCmd(m.activeChan.TeamID, m.activeChan.ID, m.threadTS, true))
				}
			}
		case "sections_changed", "inbox_changed", "auth_error", "draft_changed", "update_available", "users_changed", "zen_changed":
			cmds = append(cmds, m.loadBootstrapCmd(m.activeTeam))
			if m.triageMode && ev.Type == "inbox_changed" {
				cmds = append(cmds, m.loadTriageCmd())
			}
		case "navigate":
			if !m.popoutMode {
				if ev.Triage {
					cmds = append(cmds, m.enterTriageMode())
				} else if ev.ChannelID != "" {
					m.exitTriageMode()
					cmds = append(cmds, m.navigationWorkspaceCmd(ev.TeamID))
					hit := store.Message{
						TeamID:    ev.TeamID,
						ChannelID: ev.ChannelID,
						TS:        ev.TS,
						ThreadTS:  ev.ThreadTS,
					}
					if hit.TS == "" {
						hit.TS = hit.ThreadTS
					}
					if hit.TS != "" {
						cmds = append(cmds, m.jumpToSearchHit(hit))
					} else {
						m.pushNavHistory()
						m.modal = modalNone
						m.modalInput.Blur()
						m.openConversation(m.channelFor(ev.TeamID, ev.ChannelID, ""), "")
						cmds = append(cmds, m.loadMessagesCmd(ev.TeamID, ev.ChannelID, true))
					}
				}
			}
		case "message", "message_changed", "message_deleted", "reaction":
			if ev.Type == "message" && ev.ChannelID == m.typingChanID && (m.typingUserID == "" || ev.UserID == m.typingUserID) {
				m.typingNotice = ""
				m.typingChanID = ""
				m.typingUserID = ""
			}
			if m.activeChan != nil && ev.ChannelID == m.activeChan.ID {
				cmds = append(cmds, m.loadMessagesCmd(m.activeChan.TeamID, m.activeChan.ID, false))
				if m.threadOpen && m.threadTS != "" {
					cmds = append(cmds, m.loadThreadCmd(m.activeChan.TeamID, m.activeChan.ID, m.threadTS, false))
				}
			}
		case "typing":
			if m.activeChan != nil && ev.ChannelID == m.activeChan.ID {
				name := ev.UserID
				if u, ok := m.userByID[ev.UserID]; ok {
					name = u.BestName()
				}
				m.typingNotice = name + " is typing…"
				m.typingChanID = ev.ChannelID
				m.typingUserID = ev.UserID
				m.typingSeq++
				seq := m.typingSeq
				cmds = append(cmds, tea.Tick(5*time.Second, func(time.Time) tea.Msg {
					return clearTypingMsg{seq: seq}
				}))
			}
		}
		return m, tea.Batch(cmds...)

	case tea.KeyPressMsg:
		return m.handleKey(msg)
	}

	if m.focus == focusComposer && m.modal == modalNone {
		var cmd tea.Cmd
		m.composer, cmd = m.composer.Update(msg)
		return m, cmd
	}
	if m.modal == modalSwitcher || m.modal == modalSearch || m.modal == modalReact || m.modal == modalUpload {
		var cmd tea.Cmd
		m.modalInput, cmd = m.modalInput.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (r clickRect) contains(x, y int) bool {
	return r.x2 > r.x1 && r.y2 > r.y1 && x >= r.x1 && x < r.x2 && y >= r.y1 && y < r.y2
}

func (m *Model) handleMouseWheel(msg tea.MouseWheelMsg) (tea.Model, tea.Cmd) {
	mouse := msg.Mouse()
	delta := -1
	if mouse.Button == tea.MouseWheelDown {
		delta = 1
	} else if mouse.Button != tea.MouseWheelUp {
		return m, nil
	}
	if m.modal == modalMove {
		m.move.step(delta)
		return m, nil
	}
	if m.modal == modalSearch {
		next := m.searchIdx + delta
		if next < 0 {
			next = 0
		}
		if len(m.searchRes) > 0 && next >= len(m.searchRes) {
			next = len(m.searchRes) - 1
		}
		m.searchIdx = next
		return m, nil
	}
	if m.modal == modalNone && m.triageMode {
		next := m.triageIdx + delta
		return m, m.selectTriageIndex(next)
	}
	if m.modal == modalReact {
		cols := m.emojiGridCols()
		filtered := FilterEmojis(m.emojiCatalog, m.modalInput.Value(), 120)
		next := m.emojiIdx + delta*cols
		if next < 0 {
			next = 0
		}
		if len(filtered) > 0 && next >= len(filtered) {
			next = len(filtered) - 1
		}
		m.emojiIdx = next
		return m, nil
	}
	if m.modal != modalNone {
		return m, nil
	}
	sw := m.sidebarWidth()
	now := time.Now()
	// Use gentle 1-line steps during rapid macOS trackpad momentum bursts, 3 lines for discrete wheel clicks.
	step := 3
	if now.Sub(m.lastWheelTime) < 40*time.Millisecond {
		step = 1
	}
	m.lastWheelTime = now

	switch {
	case sw > 0 && mouse.X < sw:
		maxRows := m.sidebarMaxRows
		if maxRows < 1 {
			maxRows = 10
		}
		maxScroll := len(m.sidebarRows) - maxRows
		if maxScroll < 0 {
			maxScroll = 0
		}
		nextScroll := m.sidebarScroll + delta*step
		if nextScroll < 0 {
			nextScroll = 0
		}
		if nextScroll > maxScroll {
			nextScroll = maxScroll
		}
		m.sidebarScroll = nextScroll
		// Keep sidebarIdx inside the scrolled viewport so renderSidebar doesn't snap back.
		m.keepSidebarCursorInView(m.sidebarScroll, maxRows)
	case m.threadOpen && m.threadRect.contains(mouse.X, mouse.Y):
		if m.threadMaxScroll <= 0 {
			return m, nil
		}
		cur := m.threadScroll
		if cur < 0 {
			cur = m.threadMaxScroll
		}
		next := cur + delta*step
		if next <= 0 {
			m.threadScroll = 0
		} else if next >= m.threadMaxScroll {
			m.threadScroll = -1
		} else {
			m.threadScroll = next
		}
		m.threadManualScroll = true
	default:
		if m.timelineMaxScroll <= 0 {
			if delta < 0 {
				return m, m.loadOlderCmd(true)
			}
			return m, nil
		}
		cur := m.timelineScroll
		if cur < 0 {
			cur = m.timelineMaxScroll
		}
		next := cur + delta*step
		if next <= 0 {
			m.timelineScroll = 0
		} else if next >= m.timelineMaxScroll {
			m.timelineScroll = -1
		} else {
			m.timelineScroll = next
		}
		m.timelineManualScroll = true
		if delta < 0 && next <= olderWheelMargin {
			return m, m.loadOlderCmd(cur == 0)
		}
	}
	return m, nil
}

func (m *Model) handleMouseClick(msg tea.MouseClickMsg) (tea.Model, tea.Cmd) {
	mouse := msg.Mouse()
	if mouse.Button == tea.MouseRight && m.modal == modalNone && !m.triageMode && mouse.X < m.sidebarWidth() {
		if idx, ok := m.sidebarHitY[mouse.Y]; ok {
			for _, row := range m.sidebarRows {
				if row.isSelectable() {
					if idx == 0 {
						return m, m.openMove(row.channel, false)
					}
					idx--
				}
			}
		}
		if key, ok := m.sidebarSectionHits[mouse.Y]; ok {
			return m, m.openSectionEditor(key)
		}
	}
	if mouse.Button != tea.MouseLeft {
		return m, nil
	}

	// 1. Active modal clicks
	if m.modal != modalNone {
		return m.handleModalClick(mouse.X, mouse.Y)
	}

	// 1b. Priority Triage queue clicks
	if m.triageMode {
		if idx, ok := m.triageHitY[mouse.Y]; ok {
			m.triageReplyFocus = false
			m.composer.Blur()
			return m, m.selectTriageIndex(idx)
		}
		return m, nil
	}

	// 2. Sidebar clicks
	sw := m.sidebarWidth()
	if sw > 0 && mouse.X < sw {
		if m.sidebarSettingsRect.contains(mouse.X, mouse.Y) {
			m.sidebarFiltering = false
			m.sidebarFilter.Blur()
			m.modal = modalSettings
			m.settingsIdx = 0
			m.settingsMutedView = false
			m.settingsMutedIdx = 0
			return m, m.loadSettingsCmd()
		}
		if m.sidebarFilterRect.contains(mouse.X, mouse.Y) {
			// Clicking the right-hand [×] clears an active filter; otherwise focus the live filter box.
			if strings.TrimSpace(m.sidebarFilter.Value()) != "" && mouse.X >= m.sidebarFilterRect.x2-4 {
				m.sidebarFilter.SetValue("")
				m.sidebarFiltering = false
				m.sidebarFilter.Blur()
				m.sidebarIdx = 0
				m.rebuildSidebarRows()
				return m, nil
			}
			m.setFocus(focusSidebar)
			m.sidebarHeader = ""
			m.sidebarFiltering = true
			m.sidebarFilter.Focus()
			return m, nil
		}
		if m.sidebarTabUnreads.contains(mouse.X, mouse.Y) {
			m.sidebarFiltering = false
			m.sidebarFilter.Blur()
			if strings.TrimSpace(m.sidebarFilter.Value()) != "" {
				m.sidebarFilter.SetValue("")
			}
			if !m.unreadsOnly {
				m.unreadsOnly = true
				m.sidebarIdx = 0
				m.rebuildSidebarRows()
				return m, m.setStatus("Showing unread channels & DMs only")
			}
			m.rebuildSidebarRows()
			return m, nil
		}
		if m.sidebarTabAll.contains(mouse.X, mouse.Y) {
			m.sidebarFiltering = false
			m.sidebarFilter.Blur()
			if m.unreadsOnly {
				m.unreadsOnly = false
				m.sidebarIdx = 0
				m.rebuildSidebarRows()
				return m, m.setStatus("Showing all channels & DMs")
			}
			return m, nil
		}
		if secKey, ok := m.sidebarSectionHits[mouse.Y]; ok {
			if m.sidebarFiltering {
				return m, nil
			}
			m.sidebarFiltering = false
			m.sidebarFilter.Blur()
			m.toggleSidebarSection(secKey)
			m.setFocus(focusSidebar)
			return m, nil
		}
		if idx, ok := m.sidebarHitY[mouse.Y]; ok {
			m.sidebarFiltering = false
			m.sidebarFilter.Blur()
			m.sidebarHeader = ""
			m.sidebarIdx = idx
			if cmd := m.activateSelectedSidebarRow(); cmd != nil {
				return m, cmd
			}
			return m, nil
		}
		m.setFocus(focusSidebar)
		return m, nil
	}

	// 3. Composer click (bottom box of active timeline or thread pane)
	if m.composerRect.contains(mouse.X, mouse.Y) {
		m.setFocus(focusComposer)
		return m, nil
	}

	// 4. Thread pane clicks (when open)
	if m.threadOpen && m.threadRect.contains(mouse.X, mouse.Y) {
		if m.threadCloseRect.contains(mouse.X, mouse.Y) && m.opts.ThreadTS == "" {
			m.closeThread()
			return m, nil
		}
		if m.cfg.CopyOnSelect {
			m.sel = textSelection{dragging: true, startX: mouse.X, startY: mouse.Y, endX: mouse.X, endY: mouse.Y, bounds: m.threadRect}
		}
		if idx, ok := m.threadHitY[mouse.Y]; ok && idx >= 0 && idx < len(m.threadMsgs) {
			m.threadIdx = idx
		}
		m.setFocus(focusThread)
		return m, nil
	}

	// 5. Timeline clicks (select message, click thread hint, or double-click to open thread)
	if m.timelineRect.contains(mouse.X, mouse.Y) {
		if m.cfg.CopyOnSelect {
			m.sel = textSelection{dragging: true, startX: mouse.X, startY: mouse.Y, endX: mouse.X, endY: mouse.Y, bounds: m.timelineRect}
		}
		if idx, ok := m.timelineThreadY[mouse.Y]; ok && idx >= 0 && idx < len(m.messages) && m.activeChan != nil {
			m.msgIdx = idx
			return m.openThreadForMessage(m.messages[idx])
		}
		if idx, ok := m.timelineHitY[mouse.Y]; ok && idx >= 0 && idx < len(m.messages) {
			now := time.Now()
			isDouble := idx == m.lastClickMsgIdx && now.Sub(m.lastClickTime) < 450*time.Millisecond
			m.lastClickMsgIdx = idx
			m.lastClickTime = now
			m.msgIdx = idx
			m.setFocus(focusTimeline)
			if isDouble && m.activeChan != nil {
				return m.openThreadForMessage(m.messages[idx])
			}
			return m, nil
		}
		m.setFocus(focusTimeline)
	}
	return m, nil
}

func (m *Model) openThreadForMessage(sel store.Message) (tea.Model, tea.Cmd) {
	if m.activeChan == nil || !m.inActiveChannel(sel) {
		return m, nil
	}
	tts := sel.TS
	if sel.ThreadTS != "" {
		tts = sel.ThreadTS
	}
	m.openConversation(*m.activeChan, tts)
	m.threadScroll = -1
	var cmds []tea.Cmd
	cmds = append(cmds, m.loadThreadCmd(m.activeChan.TeamID, m.activeChan.ID, tts, true))
	if th, ok := m.unreadThreadByKey[m.activeChan.TeamID+"/"+m.activeChan.ID+"/"+tts]; ok {
		cmds = append(cmds, m.markThreadReadCmd(th))
	}
	return m, tea.Batch(cmds...)
}

func (m *Model) handleModalClick(x, y int) (tea.Model, tea.Cmd) {
	if m.modal == modalSectionEditor && m.sectionEditor.saving {
		return m, nil
	}
	// Clicking outside the modal dismisses it.
	if !m.modalBoxRect.contains(x, y) {
		m.modal = modalNone
		m.modalInput.Blur()
		return m, nil
	}

	switch m.modal {
	case modalMove:
		for _, hit := range m.modalItemHits {
			if hit.contains(x, y) {
				if m.move.selecting {
					m.move.toggle(hit.idx)
					return m, nil
				}
				return m, m.submitMove(hit.idx)
			}
		}
	case modalSectionEditor:
		for _, r := range m.modalItemHits {
			if r.contains(x, y) {
				return m.handleModalKey(tea.KeyPressMsg{Code: rune(r.idx)})
			}
		}
	case modalHelp, modalImagePreview:
		m.modal = modalNone
		return m, nil

	case modalSettings:
		for _, r := range m.modalItemHits {
			if r.contains(x, y) {
				return m.handleSettingsClick(r.idx)
			}
		}

	case modalZen:
		for _, r := range m.modalItemHits {
			if r.contains(x, y) {
				return m, m.activateZenOption(r.idx)
			}
		}

	case modalConfirmQuit:
		for _, r := range m.modalItemHits {
			if r.contains(x, y) {
				if r.idx == 1 {
					return m, tea.Quit
				}
				m.modal = modalNone
				return m, nil
			}
		}

	case modalReact:
		for _, r := range m.modalItemHits {
			if r.contains(x, y) {
				m.emojiIdx = r.idx
				return m.confirmEmojiSelection()
			}
		}

	case modalSwitcher:
		for _, r := range m.modalItemHits {
			if r.contains(x, y) {
				filtered := m.filteredChannels(m.modalInput.Value())
				if r.idx >= 0 && r.idx < len(filtered) {
					ch := filtered[r.idx]
					if !m.isActiveChannel(ch.TeamID, ch.ID) {
						m.pushNavHistory()
					}
					m.modal = modalNone
					m.modalInput.Blur()
					m.openConversation(ch, "")
					m.timelineScroll = -1
					m.threadScroll = -1
					return m, m.loadMessagesCmd(ch.TeamID, ch.ID, false)
				}
			}
		}

	case modalSearch:
		for _, r := range m.modalItemHits {
			if r.contains(x, y) {
				return m.handleSearchClick(r.idx)
			}
		}
	}
	return m, nil
}

// jumpToSearchHit closes the search modal and opens the hit's channel with the
// hit selected (inside its thread when it is a reply).
func (m *Model) jumpToSearchHit(hit store.Message) tea.Cmd {
	m.pushNavHistory()
	m.modal = modalNone
	m.modalInput.Blur()
	j := newSearchJump(hit)
	threadTS := ""
	if j.inThread {
		threadTS = j.parentTS
		if m.threadTS != threadTS {
			m.threadMsgs = nil
			m.threadScroll = -1
		}
	}
	m.openConversation(m.channelFor(hit.TeamID, hit.ChannelID, hit.ChannelName), threadTS)
	m.setFocus(focusTimeline)
	m.pendingJump = j
	return m.loadMessagesAroundCmd(hit.TeamID, hit.ChannelID, j.parentTS)
}

func (m *Model) confirmEmojiSelection() (tea.Model, tea.Cmd) {
	filtered := FilterEmojis(m.emojiCatalog, m.modalInput.Value(), 120)
	var chosen *EmojiEntry
	if m.emojiIdx >= 0 && m.emojiIdx < len(filtered) {
		e := filtered[m.emojiIdx]
		chosen = &e
	}
	rawTyped := strings.TrimSpace(m.modalInput.Value())
	m.modal = modalNone
	m.modalInput.Blur()

	if m.emojiForInsert {
		if chosen != nil {
			ins := chosen.Glyph
			if chosen.IsCustom {
				ins = ":" + chosen.Name + ":"
			}
			val := m.composer.Value()
			if val != "" && !strings.HasSuffix(val, " ") && !strings.HasSuffix(val, "\n") {
				val += " "
			}
			m.composer.SetValue(val + ins + " ")
		}
		m.setFocus(focusComposer)
		return m, nil
	}

	emojiName := rawTyped
	if chosen != nil {
		emojiName = chosen.Name
	}
	if t := m.reactTarget; emojiName != "" && t != nil {
		m.reactTarget = nil
		return m, func() tea.Msg {
			err := m.client.Call(m.ctx, "react", rpc.ReactParams{TeamID: t.teamID, Channel: t.channelID, TS: t.ts, Emoji: emojiName}, nil)
			return actionResultMsg{status: "Reacted " + LookupEmoji(sanitizeTerminalText(emojiName)), statusRendered: true, err: err, reload: true}
		}
	}
	return m, nil
}

func (m *Model) setFocus(f focusArea) {
	if m.vim.enabled && (f != focusComposer || m.focus != focusComposer) {
		m.composer.ClearSelection()
		m.vim = vimComposer{enabled: true}
		if f == focusComposer {
			m.vim.insertStart = snapshotOf(&m.composer)
			if reg := m.copyMode.last; reg.key == m.activeKey() {
				m.vim.register, m.vim.linewise = reg.Text, reg.Linewise
			}
		}
	}
	m.focus = f
	if f == focusComposer {
		m.composer.Focus()
		m.updateComposerAutocomplete()
	} else {
		m.composer.Blur()
		m.clearComposerAutocomplete()
	}
}

func (m *Model) sidebarWidth() int {
	if !m.sidebarShown || m.popoutMode {
		return 0
	}
	if m.width >= 120 {
		return 28
	}
	if m.width >= 96 {
		return 25
	}
	return 22
}

func (m *Model) resizeComposer() {
	w := m.width - m.sidebarWidth()
	if m.threadOpen && w >= 90 {
		w = int(float64(w) * 0.58)
	}
	// Outer pane border+padding (4) + composer border+padding (4).
	w -= 8
	if w < 18 {
		w = 18
	}
	m.composer.SetWidth(w)
}

func (m *Model) loadDraftIntoComposer() {
	// In triage mode the composer belongs to the triage reply, not to the active channel.
	if m.activeChan == nil || m.editingTS != "" || m.focus == focusComposer || m.triageMode {
		return
	}
	if m.composerHasUnsentText() || m.restoreUnsent() {
		return // never replace what the user typed with a saved draft
	}
	m.setComposerDraft(m.draftsByKey[m.activeKey()].Text)
}

func (m *Model) handleKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	pendingCopy := m.copyMode.prefix
	if pendingCopy {
		m.setStatus("")
	}

	if m.modal == modalSectionEditor && m.sectionEditor.saving && key != "ctrl+c" {
		return m, nil
	}
	if key == "ctrl+c" {
		if m.modal == modalConfirmQuit {
			return m, tea.Quit
		}
		m.modal = modalConfirmQuit
		m.modalInput.Blur()
		return m, nil
	}

	if m.modal != modalNone {
		return m.handleModalKey(msg)
	}

	if m.triageMode {
		return m.handleTriageKey(msg)
	}

	if m.copyKey != "" && !m.sidebarFiltering {
		first, second, chord := strings.Cut(m.copyKey, " ")
		if pendingCopy {
			switch key {
			case second:
				return m, m.openTranscript()
			case "esc":
				return m, nil
			}
		} else if key == first {
			if !chord {
				return m, m.openTranscript()
			}
			cmd := m.setStatus(first + "  " + second + " copy · Esc cancel")
			m.copyMode.prefix = true
			return m, cmd
		}
	}

	// Global shortcuts available even while composing.
	switch key {
	case "ctrl+l":
		return m, tea.ClearScreen
	case "ctrl+k":
		m.openModal(modalSwitcher, "Jump to any channel or DM…")
		return m, nil
	case "ctrl+e":
		return m, m.openExternalEditorCmd()
	case "ctrl+v":
		return m, m.pasteClipboardImageCmd()
	}

	if m.sidebarFiltering {
		count := m.selectableSidebarCount()
		switch key {
		case "esc":
			m.sidebarFiltering = false
			m.sidebarFilter.Blur()
			m.sidebarFilter.SetValue("")
			m.sidebarIdx = 0
			m.rebuildSidebarRows()
			return m, nil
		case "down", "ctrl+n", "ctrl+j":
			if m.sidebarIdx < count-1 {
				m.sidebarIdx++
			}
			return m, nil
		case "up", "ctrl+p":
			if m.sidebarIdx > 0 {
				m.sidebarIdx--
			}
			return m, nil
		case "enter":
			m.sidebarFiltering = false
			m.sidebarFilter.Blur()
			return m, m.activateSelectedSidebarRow()
		}
		var cmd tea.Cmd
		m.sidebarFilter, cmd = m.sidebarFilter.Update(msg)
		m.sidebarIdx = 0
		m.rebuildSidebarRows()
		return m, cmd
	}

	if m.focus == focusComposer {
		if m.acActive && len(m.acItems) > 0 {
			switch key {
			case "esc":
				m.acDismissedAt = m.acStart
				m.acDismissedTrigger = m.acTrigger
				m.clearComposerAutocomplete()
				return m, nil
			case "down", "ctrl+n":
				m.acIdx = (m.acIdx + 1) % len(m.acItems)
				return m, nil
			case "up", "ctrl+p":
				m.acIdx--
				if m.acIdx < 0 {
					m.acIdx = len(m.acItems) - 1
				}
				return m, nil
			case "tab", "enter":
				m.acceptComposerAutocomplete()
				return m, nil
			}
		}
		if m.vim.enabled && m.vimKey(key) {
			// Reposition the viewport after direct cursor and selection changes.
			var cmd tea.Cmd
			m.composer, cmd = m.composer.Update(tea.KeyPressMsg{})
			return m, cmd
		}
		switch key {
		case "esc":
			wasEditing := m.editingTS != ""
			m.editingTS = ""
			m.pendingFiles = nil
			m.clearComposerAutocomplete()
			m.setFocus(focusTimeline)
			if wasEditing {
				m.setComposerDraft("")
				m.loadDraftIntoComposer()
			}
			return m, nil
		case "ctrl+o", "alt+e":
			m.clearComposerAutocomplete()
			m.emojiForInsert = true
			m.emojiIdx = 0
			m.openModal(modalReact, "Filter emojis or use arrows to browse…")
			return m, m.queuePickerCustomEmojisCmd()
		case "tab":
			m.acDismissedAt = -1
			m.acDismissedTrigger = 0
			m.updateComposerAutocomplete()
			if m.acActive && len(m.acItems) > 0 {
				m.acceptComposerAutocomplete()
			}
			return m, nil
		case "alt+enter", "ctrl+j":
			m.clearComposerAutocomplete()
			var cmd tea.Cmd
			m.composer, cmd = m.composer.Update(tea.KeyPressMsg{Code: tea.KeyEnter})
			return m, cmd
		case "enter":
			return m.submitComposer()
		}
		var cmd tea.Cmd
		m.composer, cmd = m.composer.Update(msg)
		if files := DetectDroppedFiles(m.composer.Value()); len(files) > 0 {
			m.pendingFiles = append(m.pendingFiles, files...)
			m.composer.SetValue("")
			m.clearComposerAutocomplete()
			m.statusLine = fmt.Sprintf("📎 Attached %d file(s) — press Enter to upload (Esc cancels)", len(m.pendingFiles))
			return m, cmd
		}
		m.updateComposerAutocomplete()
		return m, cmd
	}

	// Navigation mode keys.
	switch key {
	case "s":
		if m.focus == focusSidebar {
			if i := m.sidebarCursorRow(); i >= 0 {
				return m, m.openSectionEditor(m.sidebarRows[i].sectionKey)
			}
			return m, m.openSectionEditor("")
		}
		return m, nil
	case "q":
		m.modal = modalConfirmQuit
		return m, nil
	case "?":
		m.modal = modalHelp
		return m, nil
	case "A", "ctrl+a":
		return m, m.launchAgentHandoffCmd()
	case "T":
		return m, m.enterTriageMode()
	case "Z":
		m.openZenModal()
		return m, nil
	case "ctrl+u":
		m.openModal(modalUpload, "Path to file to upload…")
		return m, nil
	case ",", "S":
		m.modal = modalSettings
		m.settingsIdx = 0
		m.settingsMutedView = false
		m.settingsMutedIdx = 0
		return m, m.loadSettingsCmd()
	case "i", "a":
		m.setFocus(focusComposer)
		return m, nil
	case "U":
		m.errLine = ""
		return m, tea.Batch(m.setStatus("Checking GitHub Releases for update…"), m.selfUpdateCmd())
	case "u":
		if !m.popoutMode {
			m.unreadsOnly = !m.unreadsOnly
			m.sidebarIdx = 0
			m.rebuildSidebarRows()
			if m.unreadsOnly {
				return m, m.setStatus("Showing unread channels & DMs only (press u for All)")
			}
			return m, m.setStatus("Showing all channels & DMs (press u for Unreads only)")
		}
		return m, nil
	case "[":
		if !m.popoutMode {
			m.sidebarShown = !m.sidebarShown
			m.resizeComposer()
		}
		return m, nil
	case "/":
		if m.focus == focusSidebar && !m.popoutMode {
			m.sidebarHeader = ""
			m.sidebarFiltering = true
			m.sidebarFilter.Focus()
			return m, nil
		}
		return m, m.openSearchModal()
	case "F":
		if m.sidebarShown && !m.popoutMode {
			m.setFocus(focusSidebar)
			m.sidebarHeader = ""
			m.sidebarFiltering = true
			m.sidebarFilter.Focus()
		}
		return m, nil
	case "tab":
		m.cycleFocus(1)
		return m, nil
	case "shift+tab":
		m.cycleFocus(-1)
		return m, nil
	case "esc":
		if m.drawer != nil {
			m.drawer = nil
			return m, nil
		}
		if m.focus == focusSidebar && strings.TrimSpace(m.sidebarFilter.Value()) != "" {
			m.sidebarFilter.SetValue("")
			m.sidebarIdx = 0
			m.rebuildSidebarRows()
			return m, nil
		}
		if m.threadOpen && m.opts.ThreadTS == "" {
			m.closeThread()
		}
		return m, nil
	case "b", "alt+left", "alt+[":
		return m, m.navigateBack()
	case "B", "alt+right", "alt+]":
		return m, m.navigateForward()
	case "w":
		m.cycleWorkspace()
		SetActiveEmojiTeam(m.activeTeam)
		return m, m.loadBootstrapCmd(m.activeTeam)
	case "r":
		cmds := []tea.Cmd{
			m.setStatus("Syncing with Slack…"),
			func() tea.Msg {
				ctx, cancel := context.WithTimeout(m.ctx, 12*time.Second)
				defer cancel()
				_ = m.client.Call(ctx, "sync", nil, nil)
				return actionResultMsg{status: "Synced", reInbox: true}
			},
			m.loadBootstrapCmd(m.activeTeam),
		}
		if m.activeChan != nil {
			cmds = append(cmds, m.loadMessagesCmd(m.activeChan.TeamID, m.activeChan.ID, true))
			if m.threadOpen && m.threadTS != "" {
				cmds = append(cmds, m.loadThreadCmd(m.activeChan.TeamID, m.activeChan.ID, m.threadTS, true))
			}
		}
		return m, tea.Batch(cmds...)
	case "m":
		if m.focus == focusSidebar {
			if m.sidebarHeader != "" {
				return m, nil
			}
			if row := m.selectedSidebarRow(); row != nil && row.thread != nil {
				return m, m.markThreadReadCmd(*row.thread)
			}
		}
		if m.focus == focusThread && m.threadOpen && m.activeChan != nil && m.threadTS != "" {
			if th, ok := m.unreadThreadByKey[m.activeChan.TeamID+"/"+m.activeChan.ID+"/"+m.threadTS]; ok {
				return m, m.markThreadReadCmd(th)
			}
		}
		var target *store.Channel
		if m.focus == focusSidebar {
			target = m.selectedSidebarChannel()
		}
		if target == nil {
			if m.activeChan != nil && (m.activeChan.UnreadCount > 0 || m.activeChan.MentionCount > 0 || !m.unreadsOnly) {
				target = m.activeChan
			} else if sel := m.selectedSidebarChannel(); sel != nil {
				target = sel
			} else {
				target = m.activeChan
			}
		}
		if target != nil {
			ch := *target
			// Optimistically clear unread/mention counts so rapid `m`, `m`, `m` triage in the sidebar works instantaneously.
			for i := range m.channels {
				if m.channels[i].TeamID == ch.TeamID && m.channels[i].ID == ch.ID {
					m.channels[i].UnreadCount = 0
					m.channels[i].MentionCount = 0
					m.channelByID[ch.ID] = m.channels[i]
					break
				}
			}
			if m.activeChan != nil && m.activeChan.ID == ch.ID {
				m.activeChan.UnreadCount = 0
				m.activeChan.MentionCount = 0
			}
			m.rebuildSidebarRows()
			statusCmd := m.setStatus("Marked " + ch.DisplayName + " read")
			return m, tea.Batch(statusCmd, func() tea.Msg {
				err := m.client.Call(m.ctx, "mark_read", rpc.MarkReadParams{TeamID: ch.TeamID, Channel: ch.ID, Immediate: true}, nil)
				return actionResultMsg{status: "Marked " + ch.DisplayName + " read", err: err, reInbox: true}
			})
		}
	case "M":
		var target *store.Channel
		if m.focus == focusSidebar {
			target = m.selectedSidebarChannel()
		}
		if target == nil {
			target = m.activeChan
		}
		if target != nil {
			ch := *target
			return m, m.setChannelMuted(ch, !ch.IsMuted)
		}
	case "V":
		return m, m.pasteClipboardImageCmd()
	case "p":
		if m.activeChan != nil {
			tts := ""
			if m.threadOpen {
				tts = m.threadTS
			}
			label := m.activeChan.DisplayName
			if err := rex.PopOutTab(label, m.activeChan.TeamID, m.activeChan.ID, tts); err != nil {
				return m, m.setError(err.Error())
			}
			host := rex.TerminalHost()
			if host == "" {
				host = "terminal"
			}
			return m, m.setStatus("Popped out " + m.activeChan.DisplayName + " to a " + host + " tab")
		}
		return m, nil
	case "f":
		if m.activeChan != nil {
			tts := ""
			if m.threadOpen {
				tts = m.threadTS
			}
			label := m.activeChan.DisplayName
			if err := rex.PopOutFloat(label, m.activeChan.TeamID, m.activeChan.ID, tts); err != nil {
				return m, m.setError(err.Error())
			}
			host := rex.TerminalHost()
			if host == "" {
				host = "terminal"
			}
			return m, m.setStatus("Popped out " + m.activeChan.DisplayName + " as a floating " + host + " pane")
		}
		return m, nil
	}

	switch m.focus {
	case focusSidebar:
		switch key {
		case "j", "down":
			m.focusSidebarRow(m.sidebarCursorRow() + 1)
		case "k", "up":
			m.focusSidebarRow(m.sidebarCursorRow() - 1)
		case "g":
			m.focusSidebarRow(0)
		case "G":
			m.focusSidebarRow(len(m.sidebarRows) - 1)
		case "x", "X":
			if row := m.selectedSidebarRow(); row != nil {
				return m, m.openMove(row.channel, key == "X")
			}
		case "z", " ", "space":
			m.toggleSidebarSection(m.selectedSidebarSectionKey())
		case "enter", "l", "right":
			return m, m.activateSelectedSidebarRow()
		}

	case focusTimeline, focusThread:
		return m.handleMessageNavKey(key)
	}
	return m, nil
}

func (m *Model) handleMessageNavKey(key string) (tea.Model, tea.Cmd) {
	list := m.messages
	idx := &m.msgIdx
	manual := &m.timelineManualScroll
	if m.focus == focusThread {
		list = m.threadMsgs
		idx = &m.threadIdx
		manual = &m.threadManualScroll
	}

	switch key {
	case "j", "down":
		*manual = false
		if *idx < len(list)-1 {
			*idx++
		}
	case "k", "up", "g":
		*manual = false
		atTop := *idx == 0
		if key == "g" {
			*idx = 0
		} else if !atTop {
			*idx--
		}
		if m.focus == focusTimeline && *idx <= olderKeyMargin {
			return m, m.loadOlderCmd(atTop)
		}
	case "G":
		*manual = false
		if len(list) > 0 {
			*idx = len(list) - 1
		}
	case "h", "left":
		if m.focus == focusThread {
			m.setFocus(focusTimeline)
		} else if m.sidebarShown && !m.popoutMode {
			m.setFocus(focusSidebar)
		}
	case "l", "right":
		if m.focus == focusTimeline && m.threadOpen {
			m.setFocus(focusThread)
		}
	case "t", "enter":
		if m.focus == focusTimeline && m.activeChan != nil && *idx >= 0 && *idx < len(list) {
			return m.openThreadForMessage(list[*idx])
		}
	case "=":
		if m.drawer != nil {
			m.drawer = nil
			return m, nil
		}
		if sel := m.selectedMessage(); sel != nil {
			if len(sel.Reactions) == 0 {
				return m, m.setStatus("No reactions yet")
			}
			*manual = false
			m.drawer = &reactionDrawer{focus: m.focus, team: sel.TeamID, channel: sel.ChannelID, ts: sel.TS}
		}
	case "pgup", "pgdown":
		if d := m.drawer; d != nil {
			*manual = false
			if key == "pgup" {
				d.page = max(0, d.page-1)
			} else if d.page+1 < d.pages {
				d.page++
			}
		}
	case "+":
		if m.reactTarget = m.targetForSelected(); m.reactTarget != nil {
			m.emojiForInsert = false
			m.emojiIdx = 0
			m.openModal(modalReact, "Filter emojis or use arrows to browse…")
			return m, m.queuePickerCustomEmojisCmd()
		}
	case "e":
		if sel := m.selectedMessage(); sel != nil {
			// Staged files or a half-written message must not go out with the edit.
			m.stashComposer()
			m.editingTS = sel.TS
			m.setComposerDraft(sel.Text)
			m.setFocus(focusComposer)
			m.statusLine = "Editing message " + sanitizeTerminalText(sel.TS) + " (Enter saves, Esc cancels)"
		}
	case "d":
		if m.deleteTarget = m.targetForSelected(); m.deleteTarget != nil {
			m.modal = modalConfirmDelete
		}
	case "o":
		if sel := m.selectedMessage(); sel != nil {
			return m, m.openSelectedMediaCmd(*sel)
		}
	case "ctrl+y":
		if sel := m.selectedMessage(); sel != nil && m.activeChan != nil {
			p := rpc.PermalinkParams{TeamID: m.activeChan.TeamID, Channel: m.activeChan.ID, TS: sel.TS, ThreadTS: sel.ThreadTS}
			return m, func() tea.Msg {
				ctx, cancel := context.WithTimeout(m.ctx, 10*time.Second)
				defer cancel()
				var link string
				if err := m.client.Call(ctx, "permalink", p, &link); err != nil {
					return actionResultMsg{err: fmt.Errorf("copy message link: %w", err)}
				}
				return permalinkMsg(link)
			}
		}
	case "y":
		if sel := m.selectedMessage(); sel != nil {
			text := extractMessageCopyText(*sel, m.userByID, m.channelByID, &m.styles)
			return m, m.yankTextCmd(text, "message")
		}
	case "Y":
		if sel := m.selectedMessage(); sel != nil {
			text, label := extractMessageAltCopyText(*sel, m.userByID, m.channelByID, &m.styles)
			return m, m.yankTextCmd(text, label)
		}
	case "v":
		if sel := m.selectedMessage(); sel != nil {
			return m, m.previewImageCmd(*sel)
		}
	}
	return m, nil
}

func (m *Model) previewImageCmd(msg store.Message) tea.Cmd {
	if m.activeChan == nil {
		return nil
	}
	for _, f := range msg.Files {
		if !IsImageAttachment(f) {
			continue
		}
		dlURL := BestImageDownloadURL(f)
		if dlURL == "" {
			continue
		}
		teamID := m.activeChan.TeamID
		name := f.Name
		fname := filepath.Base(f.Name)
		if f.ID != "" {
			fname = f.ID + "-" + fname
		}
		cols := m.width - 14
		if cols > 64 {
			cols = 64
		}
		if cols < 20 {
			cols = 20
		}
		rows := m.height - 10
		if rows > 24 {
			rows = 24
		}
		if rows < 8 {
			rows = 8
		}
		return func() tea.Msg {
			var res rpc.DownloadResult
			if err := m.client.Call(m.ctx, "download", rpc.DownloadParams{
				TeamID:   teamID,
				URL:      dlURL,
				Filename: fname,
			}, &res); err != nil {
				return kittyPreviewMsg{err: err}
			}
			img, iw, ih, err := DecodeImageFile(res.Path)
			if err != nil {
				return kittyPreviewMsg{err: err}
			}
			c, r := fitImageCells(iw, ih, cols, rows)
			return kittyPreviewMsg{name: name, path: res.Path, img: img, cols: c, rows: r}
		}
	}
	return func() tea.Msg {
		return actionResultMsg{status: "No image attachment on selected message"}
	}
}

// inActiveChannel is false for messages still on screen from the previous channel while the
// newly opened one loads, so actions never pair their timestamp with the wrong channel.
func (m *Model) inActiveChannel(msg store.Message) bool {
	return msg.ChannelID == "" || m.isActiveChannel(msg.TeamID, msg.ChannelID)
}

func (m *Model) selectedMessage() *store.Message {
	if m.focus == focusThread {
		if m.threadIdx >= 0 && m.threadIdx < len(m.threadMsgs) && m.inActiveChannel(m.threadMsgs[m.threadIdx]) {
			return &m.threadMsgs[m.threadIdx]
		}
		return nil
	}
	if m.msgIdx >= 0 && m.msgIdx < len(m.messages) && m.inActiveChannel(m.messages[m.msgIdx]) {
		return &m.messages[m.msgIdx]
	}
	return nil
}

func (m *Model) targetForSelected() *messageTarget {
	sel := m.selectedMessage()
	if sel == nil || m.activeChan == nil {
		return nil
	}
	author := sel.AuthorName
	if author == "" {
		author = sel.Username
	}
	return &messageTarget{
		teamID:    m.activeChan.TeamID,
		channelID: m.activeChan.ID,
		ts:        sel.TS,
		author:    author,
		preview:   sel.Text,
	}
}

// safePreviewExts allowlists non-executable media and document extensions that are
// safe to hand to the OS opener (open / xdg-open) from remote Slack attachments.
var safePreviewExts = map[string]bool{
	".png": true, ".jpg": true, ".jpeg": true, ".gif": true, ".webp": true,
	".bmp": true, ".tif": true, ".tiff": true, ".heic": true, ".heif": true,
	".pdf": true, ".txt": true, ".md": true, ".csv": true, ".tsv": true,
	".json": true, ".yaml": true, ".yml": true, ".log": true, ".rtf": true,
	".mp4": true, ".mov": true, ".m4v": true, ".webm": true,
	".mp3": true, ".wav": true, ".m4a": true, ".ogg": true, ".flac": true,
	".doc": true, ".docx": true, ".xls": true, ".xlsx": true, ".ppt": true, ".pptx": true,
}

func isSafePreviewFilename(name string) bool {
	ext := strings.ToLower(filepath.Ext(strings.TrimSpace(name)))
	return safePreviewExts[ext]
}

func (m *Model) openSelectedMediaCmd(msg store.Message) tea.Cmd {
	if len(msg.Files) > 0 && m.activeChan != nil {
		f := msg.Files[0]
		dlURL := f.URLPrivateDownload
		if dlURL == "" {
			dlURL = f.URLPrivate
		}
		if dlURL != "" {
			teamID := m.activeChan.TeamID
			fname := filepath.Base(f.Name)
			if f.ID != "" {
				fname = "full-" + f.ID + "-" + fname
			}
			safeToOpen := isSafePreviewFilename(f.Name)
			return func() tea.Msg {
				ctx, cancel := context.WithTimeout(m.ctx, 60*time.Second)
				defer cancel()
				var res rpc.DownloadResult
				if err := m.client.Call(ctx, "download", rpc.DownloadParams{
					TeamID:   teamID,
					URL:      dlURL,
					Filename: fname,
				}, &res); err != nil {
					return actionResultMsg{err: err}
				}
				if !safeToOpen {
					return actionResultMsg{
						status: "Downloaded " + sanitizeTerminalText(f.Name) + " to " + sanitizeTerminalText(res.Path) + " (refused auto-open for non-previewable file type)",
					}
				}
				err := rex.Open(res.Path)
				return actionResultMsg{status: "Opened " + sanitizeTerminalText(f.Name) + " (" + sanitizeTerminalText(res.Path) + ")", err: err}
			}
		}
	}
	links := ExtractLinks(msg.Text)
	if len(links) > 0 {
		return func() tea.Msg {
			err := rex.Open(links[0])
			return actionResultMsg{status: "Opened " + links[0], err: err}
		}
	}
	return func() tea.Msg {
		return actionResultMsg{status: "No link or attachment on selected message"}
	}
}

func (m *Model) submitComposer() (tea.Model, tea.Cmd) {
	if m.activeChan == nil {
		return m, nil
	}
	rawVal := strings.TrimSpace(m.composer.Value())
	text := m.expandComposerWireTokens(rawVal)
	m.clearComposerAutocomplete()
	if text == "" && len(m.pendingFiles) == 0 {
		return m, nil
	}
	ch := *m.activeChan
	tts := ""
	if m.threadOpen {
		tts = m.threadTS
	}
	// Captured now so a failure is returned to this conversation, wherever the user is by then.
	undelivered := failedSend{key: m.activeKey(), label: ch.DisplayName, content: m.takeComposer()}
	undelivered.content.text = rawVal

	if files := undelivered.content.files; len(files) > 0 {
		m.setFocus(focusTimeline)
		sendingCmd := m.setStatus("Uploading…")
		return m, tea.Batch(sendingCmd, func() tea.Msg {
			for i, fp := range files {
				comment := ""
				if i == 0 {
					comment = text
				}
				if err := m.client.Call(m.ctx, "upload", rpc.UploadParams{
					TeamID:   ch.TeamID,
					Channel:  ch.ID,
					ThreadTS: tts,
					FilePath: fp,
					Comment:  comment,
				}, nil); err != nil {
					undelivered.content.files = files[i:]
					if i > 0 {
						undelivered.content.text = "" // already posted with the first file
					}
					return actionResultMsg{err: err, undelivered: &undelivered}
				}
			}
			label := filepath.Base(files[0])
			if len(files) > 1 {
				label = fmt.Sprintf("%d files", len(files))
			}
			return actionResultMsg{status: "Uploaded " + label + " to " + ch.DisplayName, reload: true}
		})
	}

	if editTS := undelivered.content.editTS; editTS != "" {
		m.setFocus(focusTimeline)
		sendingCmd := m.setStatus("Saving edit…")
		return m, tea.Batch(sendingCmd, func() tea.Msg {
			err := m.client.Call(m.ctx, "edit", rpc.EditParams{
				TeamID:  ch.TeamID,
				Channel: ch.ID,
				TS:      editTS,
				Text:    text,
			}, nil)
			return actionResultMsg{status: "Edited message", err: err, reload: true, undelivered: &undelivered}
		})
	}

	draftKey := undelivered.key
	_, hadDraft := m.draftsByKey[draftKey]
	if hadDraft {
		delete(m.draftsByKey, draftKey)
		m.rebuildSidebarRows()
	}
	if m.threadOpen {
		m.setFocus(focusThread)
	} else {
		m.setFocus(focusTimeline)
	}
	sendingCmd := m.setStatus("Sending…")
	return m, tea.Batch(sendingCmd, func() tea.Msg {
		err := m.client.Call(m.ctx, "send", rpc.SendParams{
			TeamID:   ch.TeamID,
			Channel:  ch.ID,
			Text:     text,
			ThreadTS: tts,
		}, nil)
		if err == nil && hadDraft {
			_ = m.client.Call(m.ctx, "draft_delete", rpc.DraftDeleteParams{
				TeamID:   ch.TeamID,
				Channel:  ch.ID,
				ThreadTS: tts,
			}, nil)
		}
		return actionResultMsg{status: "Sent to " + ch.DisplayName, err: err, reload: true, reInbox: true, undelivered: &undelivered}
	})
}

// splitCommandWords splits a shell-style command string (e.g. `code --wait` or
// `"/Applications/Sublime Text.app/Contents/SharedSupport/bin/subl" -w`) into argv tokens.
func splitCommandWords(s string) []string {
	var args []string
	var cur strings.Builder
	var quote rune
	escaped := false
	inToken := false

	for _, r := range s {
		if escaped {
			cur.WriteRune(r)
			escaped = false
			inToken = true
			continue
		}
		if r == '\\' && quote != '\'' {
			escaped = true
			inToken = true
			continue
		}
		if quote != 0 {
			if r == quote {
				quote = 0
			} else {
				cur.WriteRune(r)
			}
			continue
		}
		if r == '\'' || r == '"' {
			quote = r
			inToken = true
			continue
		}
		if r == ' ' || r == '\t' || r == '\n' || r == '\r' {
			if inToken {
				args = append(args, cur.String())
				cur.Reset()
				inToken = false
			}
			continue
		}
		cur.WriteRune(r)
		inToken = true
	}
	if inToken {
		args = append(args, cur.String())
	}
	return args
}

func (m *Model) openExternalEditorCmd() tea.Cmd {
	editor := strings.TrimSpace(os.Getenv("EDITOR"))
	if editor == "" {
		editor = "vi"
	}
	parts := splitCommandWords(editor)
	if len(parts) == 0 {
		parts = []string{"vi"}
	}
	tmp, err := os.CreateTemp("", "slack-rex-*.md")
	if err != nil {
		return func() tea.Msg { return editorFinishedMsg{err: err} }
	}
	_, _ = tmp.WriteString(m.composer.Value())
	_ = tmp.Close()
	path := tmp.Name()

	cmd := exec.Command(parts[0], append(parts[1:], path)...)
	return tea.ExecProcess(cmd, func(err error) tea.Msg {
		defer os.Remove(path)
		if err != nil {
			return editorFinishedMsg{err: err}
		}
		data, rerr := os.ReadFile(path)
		return editorFinishedMsg{text: string(data), err: rerr}
	})
}

func (m *Model) openModal(kind modalKind, placeholder string) {
	m.modal = kind
	m.modalInput.SetValue("")
	m.modalInput.Placeholder = placeholder
	m.modalInput.Focus()
	m.switcherIdx = 0
}

func (m *Model) handleModalKey(msg tea.KeyPressMsg) (tea.Model, tea.Cmd) {
	key := msg.String()
	if key == "esc" {
		if m.modal == modalSettings && m.settingsMutedView {
			m.settingsMutedView = false
			return m, nil
		}
		m.modal = modalNone
		m.settingsMutedView = false
		m.modalInput.Blur()
		return m, nil
	}

	switch m.modal {
	case modalMove:
		switch key {
		case "j", "down":
			m.move.step(1)
		case "k", "up":
			m.move.step(-1)
		case " ", "space":
			if m.move.selecting {
				m.move.toggle(m.move.index)
			}
		case "enter":
			if m.move.selecting {
				return m, m.chooseDestination()
			}
			return m, m.submitMove(m.move.index)
		}
		return m, nil
	case modalSectionEditor:
		return m, m.sectionEditorKey(msg)
	case modalHelp:
		if key == "?" || key == "q" || key == "enter" {
			m.modal = modalNone
		}
		return m, nil

	case modalSettings:
		return m.handleSettingsKey(key)

	case modalZen:
		opts := m.zenOptions()
		switch key {
		case "j", "down", "ctrl+n":
			if m.zenIdx+1 < len(opts) {
				m.zenIdx++
			}
		case "k", "up", "ctrl+p":
			if m.zenIdx > 0 {
				m.zenIdx--
			}
		case "enter", " ":
			return m, m.activateZenOption(m.zenIdx)
		case "1", "2", "3", "4", "5":
			idx := int(key[0] - '1')
			return m, m.activateZenOption(idx)
		}
		return m, nil

	case modalImagePreview:
		if key == "o" && m.previewPath != "" {
			if err := rex.Open(m.previewPath); err != nil {
				m.errLine = err.Error()
			} else {
				m.errLine = ""
				m.statusLine = "Opened " + sanitizeTerminalText(m.previewName) + " (" + sanitizeTerminalText(m.previewPath) + ")"
			}
			m.modal = modalNone
			return m, nil
		}
		if key == "q" || key == "v" || key == "enter" {
			m.modal = modalNone
		}
		return m, nil

	case modalConfirmDelete:
		if key == "y" || key == "enter" {
			m.modal = modalNone
			if t := m.deleteTarget; t != nil {
				m.deleteTarget = nil
				return m, func() tea.Msg {
					err := m.client.Call(m.ctx, "delete", rpc.DeleteParams{TeamID: t.teamID, Channel: t.channelID, TS: t.ts}, nil)
					return actionResultMsg{status: "Deleted message", err: err, reload: true}
				}
			}
		} else {
			m.modal = modalNone
		}
		return m, nil

	case modalConfirmQuit:
		if key == "y" || key == "Y" || key == "enter" {
			return m, tea.Quit
		}
		m.modal = modalNone
		return m, nil

	case modalSwitcher:
		filtered := m.filteredChannels(m.modalInput.Value())
		switch key {
		case "down", "ctrl+j", "ctrl+n":
			if m.switcherIdx < len(filtered)-1 {
				m.switcherIdx++
			}
			return m, nil
		case "up", "ctrl+k", "ctrl+p":
			if m.switcherIdx > 0 {
				m.switcherIdx--
			}
			return m, nil
		case "enter":
			m.modal = modalNone
			m.modalInput.Blur()
			if m.switcherIdx >= 0 && m.switcherIdx < len(filtered) {
				ch := filtered[m.switcherIdx]
				if !m.isActiveChannel(ch.TeamID, ch.ID) {
					m.pushNavHistory()
				}
				m.openConversation(ch, "")
				return m, m.loadMessagesCmd(ch.TeamID, ch.ID, false)
			}
			return m, nil
		}
		var cmd tea.Cmd
		m.modalInput, cmd = m.modalInput.Update(msg)
		m.switcherIdx = 0
		return m, cmd

	case modalSearch:
		return m.handleSearchKey(msg)

	case modalReact:
		cols := m.emojiGridCols()
		filtered := FilterEmojis(m.emojiCatalog, m.modalInput.Value(), 120)
		switch key {
		case "right", "tab":
			if m.emojiIdx < len(filtered)-1 {
				m.emojiIdx++
			}
			return m, nil
		case "left", "shift+tab":
			if m.emojiIdx > 0 {
				m.emojiIdx--
			}
			return m, nil
		case "down", "ctrl+j", "ctrl+n":
			if m.emojiIdx+cols < len(filtered) {
				m.emojiIdx += cols
			} else if len(filtered) > 0 {
				m.emojiIdx = len(filtered) - 1
			}
			return m, nil
		case "up", "ctrl+k", "ctrl+p":
			if m.emojiIdx-cols >= 0 {
				m.emojiIdx -= cols
			} else {
				m.emojiIdx = 0
			}
			return m, nil
		case "enter":
			return m.confirmEmojiSelection()
		}
		var cmd tea.Cmd
		m.modalInput, cmd = m.modalInput.Update(msg)
		m.emojiIdx = 0
		return m, tea.Batch(cmd, m.queuePickerCustomEmojisCmd())

	case modalUpload:
		if key == "enter" {
			raw := strings.TrimSpace(m.modalInput.Value())
			m.modal = modalNone
			m.modalInput.Blur()
			if files := DetectDroppedFiles(raw); len(files) > 0 {
				m.attachFiles(m.activeKey(), files...)
				m.statusLine = fmt.Sprintf("📎 Staged %d file(s) — press Enter to upload", len(m.pendingFiles))
			} else if raw != "" {
				m.errLine = "File not found: " + raw
			}
			return m, nil
		}
		var cmd tea.Cmd
		m.modalInput, cmd = m.modalInput.Update(msg)
		return m, cmd
	}
	return m, nil
}

func (m *Model) filteredChannels(q string) []store.Channel {
	ql := strings.ToLower(strings.TrimSpace(q))
	if ql == "" {
		if len(m.channels) > 25 {
			return m.channels[:25]
		}
		return m.channels
	}
	var out []store.Channel
	for _, c := range m.channels {
		if strings.Contains(strings.ToLower(c.DisplayName), ql) || strings.Contains(strings.ToLower(c.Name), ql) {
			out = append(out, c)
			if len(out) >= 25 {
				break
			}
		}
	}
	return out
}

func (m *Model) cycleFocus(dir int) {
	order := []focusArea{}
	if m.sidebarWidth() > 0 {
		order = append(order, focusSidebar)
	}
	order = append(order, focusTimeline)
	if m.threadOpen {
		order = append(order, focusThread)
	}
	order = append(order, focusComposer)
	for i, a := range order {
		if a == m.focus {
			next := (i + dir + len(order)) % len(order)
			m.setFocus(order[next])
			return
		}
	}
	m.setFocus(focusTimeline)
}

func (m *Model) cycleWorkspace() {
	if len(m.workspaces) <= 1 {
		return
	}
	if m.activeTeam == "" {
		m.activeTeam = m.workspaces[0].TeamID
		return
	}
	for i, w := range m.workspaces {
		if w.TeamID == m.activeTeam {
			if i == len(m.workspaces)-1 {
				m.activeTeam = ""
			} else {
				m.activeTeam = m.workspaces[i+1].TeamID
			}
			return
		}
	}
	m.activeTeam = ""
}

func (m *Model) View() tea.View {
	var v tea.View
	v.AltScreen = true
	v.MouseMode = tea.MouseModeCellMotion
	v.WindowTitle = m.windowTitle()
	v.ProgramResume = m.programResume()

	if m.width == 0 || m.height == 0 {
		v.SetContent("Loading slack-rex…")
		return v
	}

	m.frameImages = m.frameImages[:0]

	if m.modal != modalNone {
		v.SetContent(clampLines(m.renderModal(), m.height))
		if len(m.frameImages) > 0 {
			v.Images = append([]tea.Image(nil), m.frameImages...)
		}
		return v
	}

	bodyHeight := m.height - 1
	if bodyHeight < 8 {
		bodyHeight = 8
	}

	if m.triageMode {
		mainArea := clampLines(m.renderTriageView(m.width, bodyHeight), bodyHeight)
		footer := m.styles.statusBar.Width(m.width).MaxWidth(m.width).MaxHeight(1).Render(m.triageFooterText())
		frame := clampLines(lipgloss.JoinVertical(lipgloss.Left, mainArea, footer), m.height)
		m.lastScreenLines = strings.Split(frame, "\n")
		v.SetContent(frame)
		if len(m.frameImages) > 0 {
			v.Images = append([]tea.Image(nil), m.frameImages...)
		}
		return v
	}

	sw := m.sidebarWidth()
	contentWidth := m.width - sw
	if contentWidth < 30 {
		contentWidth = 30
	}

	// Reset hit-boxes for this frame.
	m.sidebarHitY = make(map[int]int)
	m.timelineHitY = make(map[int]int)
	m.timelineThreadY = make(map[int]int)
	m.threadHitY = make(map[int]int)
	m.timelineRect = clickRect{}
	m.threadRect = clickRect{}
	m.composerRect = clickRect{}
	m.threadCloseRect = clickRect{}

	var centerPane string
	if m.threadOpen && contentWidth >= 90 {
		timelineW := int(float64(contentWidth) * 0.58)
		threadW := contentWidth - timelineW
		m.timelineRect = clickRect{x1: sw, y1: 0, x2: sw + timelineW, y2: bodyHeight}
		m.threadRect = clickRect{x1: sw + timelineW, y1: 0, x2: sw + contentWidth, y2: bodyHeight}
		centerPane = lipgloss.JoinHorizontal(
			lipgloss.Top,
			m.renderTimelinePane(sw, timelineW, bodyHeight),
			m.renderThreadPane(sw+timelineW, threadW, bodyHeight),
		)
	} else if m.threadOpen && (m.copyMode.active == nil || m.copyMode.active.thread) {
		m.threadRect = clickRect{x1: sw, y1: 0, x2: sw + contentWidth, y2: bodyHeight}
		centerPane = m.renderThreadPane(sw, contentWidth, bodyHeight)
	} else {
		m.timelineRect = clickRect{x1: sw, y1: 0, x2: sw + contentWidth, y2: bodyHeight}
		centerPane = m.renderTimelinePane(sw, contentWidth, bodyHeight)
	}

	var mainArea string
	if sw > 0 {
		mainArea = lipgloss.JoinHorizontal(lipgloss.Top, m.renderSidebar(sw, bodyHeight), centerPane)
	} else {
		mainArea = centerPane
	}
	mainArea = clampLines(mainArea, bodyHeight)

	footer := m.styles.statusBar.Width(m.width).MaxWidth(m.width).MaxHeight(1).Render(m.footerText())
	frame := clampLines(lipgloss.JoinVertical(lipgloss.Left, mainArea, footer), m.height)
	frameLines := strings.Split(frame, "\n")
	m.lastScreenLines = frameLines
	if m.sel.active {
		frame = strings.Join(applySelectionHighlight(frameLines, m.sel), "\n")
	}
	if t := m.copyMode.active; t != nil && t.action != nil {
		frame = m.overlaySelectionPrompt(frame, t)
	}

	v.SetContent(frame)
	if len(m.frameImages) > 0 {
		v.Images = append([]tea.Image(nil), m.frameImages...)
	}
	return v
}

func clampLines(s string, maxLines int) string {
	if maxLines <= 0 {
		return ""
	}
	lines := strings.Split(s, "\n")
	if len(lines) <= maxLines {
		return s
	}
	return strings.Join(lines[:maxLines], "\n")
}

func (m *Model) footerText() string {
	if t := m.copyMode.active; t != nil {
		return m.transcriptHint(t)
	}
	if m.errLine != "" {
		return m.styles.errorText.Render("ERR: " + sanitizeTerminalText(m.errLine))
	}
	if m.typingNotice != "" && m.activeChan != nil && m.typingChanID == m.activeChan.ID {
		return sanitizeTerminalText(m.typingNotice)
	}
	if m.statusLine != "" {
		return m.statusLine
	}
	k := m.styles.statusKey.Render
	modeLabel := "all"
	if !m.unreadsOnly {
		modeLabel = "unreads"
	}
	prefix := ""
	if m.zenActive {
		prefix += m.styles.badgeDraft.Render(m.zenPillLabel()) + " · "
	}
	if m.latestVersion != "" {
		prefix += m.styles.badgeUnread.Render("⬆ "+m.latestVersion+" available") + " (" + k("U") + " update) · "
	}
	navHint := ""
	if m.copyKey != "" {
		navHint = k(m.copyKey) + " copy · "
	}
	if len(m.navBack) > 0 {
		navHint += k("b") + " back · "
	}
	if len(m.navForward) > 0 {
		navHint += k("B") + " fwd · "
	}
	return fmt.Sprintf("%s%s%s %s · %s triage · %s zen · %s jump · %s reply · %s agent · %s settings · %s help",
		prefix, navHint, k("u"), modeLabel, k("T"), k("Z"), k("Ctrl+K"), k("i"), k("A"), k(","), k("?"))
}

func (m *Model) currentNavLocation() (navLocation, bool) {
	if m.activeChan == nil {
		return navLocation{}, false
	}
	return navLocation{
		teamID:      m.activeChan.TeamID,
		channelID:   m.activeChan.ID,
		displayName: m.activeChan.DisplayName,
		threadOpen:  m.threadOpen,
		threadTS:    m.threadTS,
	}, true
}

func (m *Model) pushNavHistory() {
	loc, ok := m.currentNavLocation()
	if !ok {
		return
	}
	if len(m.navBack) > 0 && m.navBack[len(m.navBack)-1] == loc {
		return
	}
	m.navBack = append(m.navBack, loc)
	if len(m.navBack) > 50 {
		m.navBack = m.navBack[len(m.navBack)-50:]
	}
	m.navForward = nil
}

func (m *Model) navigationWorkspaceCmd(team string) tea.Cmd {
	if m.activeTeam == "" || team == "" || m.activeTeam == team {
		return nil
	}
	m.activeTeam = team
	return m.loadBootstrapCmd(team)
}

func (m *Model) navigateToLocation(loc navLocation) tea.Cmd {
	threadTS := ""
	if loc.threadOpen {
		threadTS = loc.threadTS
	}
	workspaceCmd := m.navigationWorkspaceCmd(loc.teamID)
	m.openConversation(m.channelFor(loc.teamID, loc.channelID, loc.displayName), threadTS)
	m.timelineScroll = -1
	m.timelineManualScroll = false
	m.threadScroll = -1
	m.threadManualScroll = false
	return tea.Batch(workspaceCmd, m.loadMessagesCmd(loc.teamID, loc.channelID, false))
}

func (m *Model) navigateBack() tea.Cmd {
	if len(m.navBack) == 0 {
		return m.setStatus("No previous screen in history")
	}
	prev := m.navBack[len(m.navBack)-1]
	m.navBack = m.navBack[:len(m.navBack)-1]
	if cur, ok := m.currentNavLocation(); ok {
		m.navForward = append(m.navForward, cur)
	}
	label := prev.displayName
	if label == "" {
		label = prev.channelID
	}
	return tea.Batch(m.setStatus("← Back to "+label), m.navigateToLocation(prev))
}

func (m *Model) navigateForward() tea.Cmd {
	if len(m.navForward) == 0 {
		return m.setStatus("No forward screen in history")
	}
	next := m.navForward[len(m.navForward)-1]
	m.navForward = m.navForward[:len(m.navForward)-1]
	if cur, ok := m.currentNavLocation(); ok {
		m.navBack = append(m.navBack, cur)
	}
	label := next.displayName
	if label == "" {
		label = next.channelID
	}
	return tea.Batch(m.setStatus("→ Forward to "+label), m.navigateToLocation(next))
}

func (m *Model) pasteClipboardImageCmd() tea.Cmd {
	key := m.activeKey() // the capture is slow enough for the user to switch channel meanwhile
	return func() tea.Msg {
		p, err := SaveClipboardImage()
		return clipboardImageMsg{key: key, path: p, err: err}
	}
}

func inlineImageKey(f store.FileAttachment) string {
	if f.ID != "" {
		return f.ID
	}
	return BestImageDownloadURL(f)
}

func (m *Model) messageAvatarURL(msg store.Message) string {
	if msg.AvatarURL != "" {
		return msg.AvatarURL
	}
	if msg.UserID != "" {
		if u, ok := m.userByID[msg.UserID]; ok && u.AvatarURL != "" {
			return u.AvatarURL
		}
	}
	return ""
}

func (m *Model) queueAvatarsCmd(teamID string, msgs []store.Message) tea.Cmd {
	if len(msgs) == 0 {
		return nil
	}
	var cmds []tea.Cmd
	seen := make(map[string]bool)
	// Walk newest-first so visible senders load first.
	for i := len(msgs) - 1; i >= 0; i-- {
		u := m.messageAvatarURL(msgs[i])
		if u == "" || seen[u] {
			continue
		}
		seen[u] = true
		if existing, ok := m.avatars[u]; ok && (existing.loading || existing.img != nil || existing.err != nil) {
			continue
		}
		m.avatars[u] = &avatarState{loading: true}
		tID := teamID
		avatarURL := u
		fname := AvatarCacheFilename(avatarURL)
		cmds = append(cmds, func() tea.Msg {
			ctx, cancel := context.WithTimeout(m.ctx, 12*time.Second)
			defer cancel()
			var res rpc.DownloadResult
			if err := m.client.Call(ctx, "download", rpc.DownloadParams{
				TeamID:   tID,
				URL:      avatarURL,
				Filename: fname,
			}, &res); err != nil {
				return avatarReadyMsg{url: avatarURL, err: err}
			}
			img, err := PrepareAvatarImage(res.Path)
			if err != nil {
				return avatarReadyMsg{url: avatarURL, err: err}
			}
			return avatarReadyMsg{url: avatarURL, img: img}
		})
		if len(cmds) >= 24 {
			break
		}
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

func (m *Model) queueMessageCustomEmojisCmd(teamID string, msgs []store.Message) tea.Cmd {
	if len(msgs) == 0 {
		return nil
	}
	var names []string
	seen := make(map[string]bool)
	for _, msg := range msgs {
		for _, n := range ExtractCustomEmojiNames(msg) {
			if !seen[n] {
				seen[n] = true
				names = append(names, n)
			}
		}
	}
	return m.queueCustomEmojisCmd(teamID, names)
}

func (m *Model) queuePickerCustomEmojisCmd() tea.Cmd {
	filtered := FilterEmojis(m.emojiCatalog, m.modalInput.Value(), 120)
	var names []string
	for _, e := range filtered {
		if e.IsCustom && CustomEmojiURL(e.Name) != "" {
			names = append(names, e.Name)
			if len(names) >= 24 {
				break
			}
		}
	}
	teamID := m.activeTeam
	if teamID == "" && m.activeChan != nil {
		teamID = m.activeChan.TeamID
	}
	return m.queueCustomEmojisCmd(teamID, names)
}

func (m *Model) queueCustomEmojisCmd(teamID string, names []string) tea.Cmd {
	if len(names) == 0 || !rex.SupportsKittyPlaceholders() {
		return nil
	}
	var cmds []tea.Cmd
	for _, rawName := range names {
		name := strings.ToLower(rawName)
		key := emojiTeamKey(teamID, name)
		if HasCustomEmojiGlyphForTeam(teamID, name) || m.emojiImgLoading[key] {
			continue
		}
		imgURL := CustomEmojiURLForTeam(teamID, name)
		if imgURL == "" {
			continue
		}
		m.emojiImgLoading[key] = true
		id := m.nextImageID
		m.nextImageID++
		tID := teamID
		fname := "emoji-" + tID + "-" + strings.ReplaceAll(name, "/", "_")
		cmds = append(cmds, func() tea.Msg {
			ctx, cancel := context.WithTimeout(m.ctx, 10*time.Second)
			defer cancel()
			var res rpc.DownloadResult
			if err := m.client.Call(ctx, "download", rpc.DownloadParams{
				TeamID:   tID,
				URL:      imgURL,
				Filename: fname,
			}, &res); err != nil {
				return customEmojiReadyMsg{teamID: tID, name: name, err: err}
			}
			pngBytes, err := PrepareEmojiPNG(res.Path)
			if err != nil {
				return customEmojiReadyMsg{teamID: tID, name: name, err: err}
			}
			txSeq := rex.EncodeKittyVirtualPNG(id, pngBytes, 2, 1)
			grid := rex.RenderKittyPlaceholderGrid(id, 2, 1)
			return customEmojiReadyMsg{teamID: tID, name: name, txSeq: txSeq, grid: grid}
		})
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

func (m *Model) queueInlineImagesCmd(teamID string, msgs []store.Message) tea.Cmd {
	if len(msgs) == 0 {
		return nil
	}
	// Preload image attachments in the most recent 12 messages so channels open instantaneously.
	start := 0
	if len(msgs) > 12 {
		start = len(msgs) - 12
	}
	maxCols := m.width - m.sidebarWidth() - 14
	if maxCols > 48 {
		maxCols = 48
	}
	if maxCols < 16 {
		maxCols = 16
	}
	maxRows := 10
	if m.height > 40 {
		maxRows = 12
	}

	var cmds []tea.Cmd
	for _, msg := range msgs[start:] {
		for _, f := range msg.Files {
			if !IsImageAttachment(f) {
				continue
			}
			dlURL := BestImageDownloadURL(f)
			if dlURL == "" {
				continue
			}
			key := inlineImageKey(f)
			if existing, ok := m.inlineImages[key]; ok && (existing.loading || existing.img != nil) {
				continue
			}
			m.inlineImages[key] = &inlineImageState{key: key, loading: true}

			fname := f.Name
			if f.ID != "" {
				fname = f.ID + "-" + filepath.Base(f.Name)
			}
			tID := teamID
			cmds = append(cmds, func() tea.Msg {
				ctx, cancel := context.WithTimeout(m.ctx, 15*time.Second)
				defer cancel()
				var res rpc.DownloadResult
				if err := m.client.Call(ctx, "download", rpc.DownloadParams{
					TeamID:   tID,
					URL:      dlURL,
					Filename: fname,
				}, &res); err != nil {
					return inlineImageReadyMsg{key: key, err: err}
				}
				img, iw, ih, err := DecodeImageFile(res.Path)
				if err != nil {
					return inlineImageReadyMsg{key: key, err: err}
				}
				cols, rows := fitImageCells(iw, ih, maxCols, maxRows)
				return inlineImageReadyMsg{
					key:  key,
					img:  img,
					path: res.Path,
					cols: cols,
					rows: rows,
				}
			})
		}
	}
	if len(cmds) == 0 {
		return nil
	}
	return tea.Batch(cmds...)
}

func (m *Model) renderTimelinePane(originX, w, h int) string {
	innerW := w - 4
	title := "Select a conversation (Ctrl+K)"
	if m.activeChan != nil {
		title = m.styles.header.Render(sanitizeTerminalText(m.activeChan.DisplayName))
		if m.activeChan.IsMuted {
			title += " " + m.styles.subtle.Render("🔇 muted")
		}
		if m.activeChan.UnreadCount > 0 {
			title += " " + m.styles.badgeUnread.Render(fmt.Sprintf("(%d unread)", m.activeChan.UnreadCount))
		}
		if m.activeChan.Topic != "" {
			topic := ReplaceEmojis(strings.Join(strings.Fields(sanitizeTerminalText(m.activeChan.Topic)), " "))
			maxTopic := innerW - lipgloss.Width(title) - 4
			if maxTopic > 12 {
				topic = ansi.Truncate(topic, maxTopic, "…")
				title += "  " + m.styles.headerTopic.Render(topic)
			}
		}
	}
	title = ansi.Truncate(title, innerW, "…")
	header := title + "\n" + m.styles.divider.Render(strings.Repeat("─", innerW))
	compView := m.renderComposer(innerW, false)

	headerH := lipgloss.Height(header)
	compH := lipgloss.Height(compView)
	// Exact inner height = h - 2 (top/bottom border).
	listH := (h - 2) - headerH - compH
	if listH < 4 {
		listH = 4
	}

	lastRead := ""
	if m.activeChan != nil {
		lastRead = m.activeChan.LastRead
	}
	baseY := 1 + headerH
	msgView := m.renderMessageList(m.messages, m.msgIdx, m.focus == focusTimeline, lastRead, originX, w, innerW, listH, baseY, m.timelineHitY, m.timelineThreadY, &m.timelineScroll, m.timelineManualScroll, &m.timelineMaxScroll, &m.timelineCache)
	if !m.threadOpen {
		m.composerRect = clickRect{x1: originX, y1: baseY + listH, x2: originX + w, y2: h}
	}

	body := lipgloss.JoinVertical(lipgloss.Left, header, msgView, compView)
	if bLines := strings.Split(body, "\n"); len(bLines) > h-2 {
		overflow := len(bLines) - (h - 2)
		if headerH+overflow < len(bLines)-compH {
			bLines = append(bLines[:headerH], bLines[headerH+overflow:]...)
			body = strings.Join(bLines, "\n")
		} else {
			body = clampLines(body, h-2)
		}
	}
	style := m.styles.pane
	if (m.copyMode.active == nil && m.focus == focusTimeline) || (m.copyMode.active != nil && !m.copyMode.active.thread) {
		style = m.styles.paneFocused
	}
	return style.Width(w).Height(h).MaxWidth(w).MaxHeight(h).Render(body)
}

func (m *Model) renderThreadPane(originX, w, h int) string {
	innerW := w - 4
	title := ansi.Truncate(m.styles.header.Render("🧵 Thread")+"  "+m.styles.subtle.Render("[Esc close]"), innerW, "…")
	m.threadCloseRect = clickRect{x1: originX + 10, y1: 1, x2: originX + w - 2, y2: 2}
	header := title + "\n" + m.styles.divider.Render(strings.Repeat("─", innerW))
	compView := m.renderComposer(innerW, true)
	headerH := lipgloss.Height(header)
	compH := lipgloss.Height(compView)
	listH := (h - 2) - headerH - compH
	if listH < 4 {
		listH = 4
	}
	baseY := 1 + headerH
	msgView := m.renderMessageList(m.threadMsgs, m.threadIdx, m.focus == focusThread, "", originX, w, innerW, listH, baseY, m.threadHitY, nil, &m.threadScroll, m.threadManualScroll, &m.threadMaxScroll, &m.threadCache)
	m.composerRect = clickRect{x1: originX, y1: baseY + listH, x2: originX + w, y2: h}
	body := lipgloss.JoinVertical(lipgloss.Left, header, msgView, compView)
	if bLines := strings.Split(body, "\n"); len(bLines) > h-2 {
		overflow := len(bLines) - (h - 2)
		if headerH+overflow < len(bLines)-compH {
			bLines = append(bLines[:headerH], bLines[headerH+overflow:]...)
			body = strings.Join(bLines, "\n")
		} else {
			body = clampLines(body, h-2)
		}
	}
	style := m.styles.pane
	if (m.copyMode.active == nil && m.focus == focusThread) || (m.copyMode.active != nil && m.copyMode.active.thread) {
		style = m.styles.paneFocused
	}
	return style.Width(w).Height(h).MaxWidth(w).MaxHeight(h).Render(body)
}

func clampLineWidth(line string, maxW int) string {
	if maxW <= 0 {
		return ""
	}
	if ansi.StringWidth(line) <= maxW {
		return line
	}
	if maxW <= 2 {
		return ansi.Truncate(line, maxW, "")
	}
	return ansi.Truncate(line, maxW, "…")
}

func (m *Model) renderMessageList(msgs []store.Message, selIdx int, focused bool, lastRead string, originX, paneW, w, maxLines, baseY int, hitY, threadHintY map[int]int, scrollTop *int, manualScroll bool, maxScrollOut *int, cache *msgListCache) string {
	t := m.copyMode.active
	if t != nil && t.thread != (cache == &m.threadCache) {
		t = nil
	}
	if t != nil {
		msgs, selIdx, focused = t.messages, t.selected, true
		cache, scrollTop, manualScroll = &t.cache, &t.top, true
	}
	if len(msgs) == 0 {
		empty := m.styles.subtle.Render("\n  No messages cached yet. Press `i` to write or `r` to refresh.")
		if maxScrollOut != nil {
			*maxScrollOut = 0
		}
		return lipgloss.NewStyle().Height(maxLines).Render(empty)
	}

	// Build/reuse cached flattened message lines so scrolling & cursor movement are O(viewport)!
	var drawer drawerLayout
	if focused && m.drawer != nil && m.drawer.matches(m) && !m.triageMode {
		drawer = drawerLayout{index: selIdx, limit: min(6, max(1, maxLines-3)), page: m.drawer.page}
	}
	if cache == nil || cache.drawer != drawer || !cache.valid || cache.rev != m.msgCacheRev || cache.width != w || cache.lastRead != lastRead {
		type imgSlot struct {
			key  string
			cols int
			rows int
		}
		type renderedEntry struct {
			copyRows       []cellSpan
			msgIdx         int
			dividers       []string
			body           string
			avatarURL      string
			hasThreadReply bool
			slots          map[string]imgSlot
		}

		entries := make([]renderedEntry, 0, len(msgs))
		var prevAuthor string
		var prevAvatar string
		var prevTime time.Time
		var prevDay string
		unreadShown := false

		for i, msg := range msgs {
			body := RenderSlackMessage(msg, m.userByID, m.channelByID, &m.styles, w-3)
			var rows []cellSpan
			if t != nil {
				body, rows = t.wrap(i, body, max(1, w-3))
			}
			if strings.TrimSpace(body) == "" && len(msg.Files) == 0 && len(msg.Reactions) == 0 {
				continue
			}

			var divs []string
			t := ParseSlackTS(msg.TS)
			day := FormatDayLabel(t)

			if day != "" && day != prevDay {
				divs = append(divs, clampLineWidth(m.renderCenteredRule(day, w, m.styles.dayDivider), w))
				prevDay = day
				prevAuthor = ""
			}

			if !unreadShown && lastRead != "" && msg.TS > lastRead && len(entries) > 0 {
				divs = append(divs, clampLineWidth(m.renderCenteredRule("New Messages", w, m.styles.unreadDivider), w))
				unreadShown = true
				prevAuthor = ""
			}

			author := msg.AuthorName
			if author == "" {
				author = msg.Username
			}
			if author == "" {
				author = msg.UserID
			}
			if author == "" {
				author = "Slack"
			}
			author = sanitizeTerminalText(author)

			avURL := m.messageAvatarURL(msg)
			grouped := author == prevAuthor && avURL == prevAvatar && !t.IsZero() && !prevTime.IsZero() && t.Sub(prevTime) < 5*time.Minute
			prevAuthor = author
			prevAvatar = avURL
			prevTime = t

			var msgBuf strings.Builder
			entryAvatarURL := ""
			if !grouped {
				headerPrefix := ""
				if avURL != "" {
					if st := m.avatars[avURL]; st == nil || st.err == nil {
						// Reserve 2 cells for the square Kitty avatar + 1 space gap so text never shifts on load.
						headerPrefix = "   "
						entryAvatarURL = avURL
					}
				}
				header := headerPrefix + m.styles.authorStyle(author).Render(author) + "  " + m.styles.timestamp.Render(FormatSlackTS(msg.TS))
				if msg.EditedTS != "" {
					header += " " + m.styles.subtle.Render("(edited)")
				}
				msgBuf.WriteString(header + "\n")
				if rows != nil {
					rows = append([]cellSpan{{lo: -1}}, rows...)
				}
			}

			if body != "" {
				msgBuf.WriteString(body)
			}
			var slots map[string]imgSlot
			for _, f := range msg.Files {
				fname := sanitizeTerminalText(f.Name)
				ftype := sanitizeTerminalText(f.Filetype)
				if IsImageAttachment(f) {
					key := inlineImageKey(f)
					if st := m.inlineImages[key]; st != nil && st.img != nil && st.rows > 0 {
						cols := st.cols
						if maxC := w - 4; maxC > 0 && cols > maxC {
							cols = maxC
						}
						if slots == nil {
							slots = make(map[string]imgSlot)
						}
						token := fmt.Sprintf("\x00IMG:%d:%s\x00", len(slots), key)
						slots[token] = imgSlot{key: key, cols: cols, rows: st.rows}
						for r := 0; r < st.rows; r++ {
							msgBuf.WriteString(fmt.Sprintf("\n%s#%d", token, r))
						}
						msgBuf.WriteString("\n" + m.styles.subtle.Render(fmt.Sprintf("🖼️ %s  (v zoom · o open)", fname)))
					} else if st != nil && st.loading {
						msgBuf.WriteString("\n" + m.styles.attachment.Render(fmt.Sprintf("🖼️ %s (loading inline preview…)", fname)))
					} else {
						msgBuf.WriteString("\n" + m.styles.attachment.Render(fmt.Sprintf("🖼️ %s (%s) — v preview · o open", fname, ftype)))
					}
				} else {
					msgBuf.WriteString("\n" + m.styles.attachment.Render(fmt.Sprintf("📎 %s (%s) — o open", fname, ftype)))
				}
			}
			if rx := FormatReactions(msg.Reactions); rx != "" {
				msgBuf.WriteString("\n" + m.styles.reactionPill.Render(rx))
				if drawer.limit > 0 && i == drawer.index {
					msgBuf.WriteString("\n" + m.renderReactionDrawer(msg, w-2, drawer.limit))
					drawer.page = m.drawer.page
				}
			}
			showThreadHints := threadHintY != nil
			if showThreadHints && msg.ReplyCount > 0 && msg.ThreadTS == msg.TS {
				label := "reply"
				if msg.ReplyCount > 1 {
					label = "replies"
				}
				if th, ok := m.unreadThreadByKey[msg.TeamID+"/"+msg.ChannelID+"/"+msg.TS]; ok && (th.UnreadCount > 0 || th.MentionCount > 0) {
					unreadBadge := fmt.Sprintf("● %d new", max(th.UnreadCount, th.MentionCount))
					if th.MentionCount > 0 {
						unreadBadge = fmt.Sprintf("● @%d new", th.MentionCount)
					}
					msgBuf.WriteString("\n" + m.styles.itemMention.Render(fmt.Sprintf("↳ 🧵 %d %s · %s  (press t)", msg.ReplyCount, label, unreadBadge)))
				} else {
					msgBuf.WriteString("\n" + m.styles.threadHint.Render(fmt.Sprintf("↳ 🧵 %d %s  (press t)", msg.ReplyCount, label)))
				}
			}

			entries = append(entries, renderedEntry{
				copyRows:       rows,
				msgIdx:         i,
				dividers:       divs,
				body:           m.styles.msgNormal.Render(msgBuf.String()),
				avatarURL:      entryAvatarURL,
				hasThreadReply: showThreadHints && msg.ReplyCount > 0 && msg.ThreadTS == msg.TS,
				slots:          slots,
			})
		}

		flat := make([]msgLineMeta, 0, len(entries)*4)
		spans := make([]msgEntrySpan, 0, len(entries))
		for ei, e := range entries {
			if ei > 0 {
				gap := msgLineMeta{msgIdx: -1}
				if t != nil {
					p := t.starts[e.msgIdx] - 1
					gap.copyRow = &cellSpan{p, p}
				}
				flat = append(flat, gap)
			}
			startLine := len(flat)
			for _, d := range e.dividers {
				flat = append(flat, msgLineMeta{line: d, msgIdx: e.msgIdx, isDivider: true})
			}
			parts := strings.Split(e.body, "\n")
			for pi, l := range parts {
				isHint := e.hasThreadReply && pi == len(parts)-1
				fm := msgLineMeta{
					line:         l,
					msgIdx:       e.msgIdx,
					isThreadHint: isHint,
				}
				if pi < len(e.copyRows) && e.copyRows[pi].lo >= 0 {
					fm.copyRow = &e.copyRows[pi]
				}
				if pi == 0 && e.avatarURL != "" {
					fm.avatarURL = e.avatarURL
				}
				if len(e.slots) > 0 && strings.Contains(l, "\x00IMG:") {
					for tok, sl := range e.slots {
						if idx := strings.Index(l, tok); idx >= 0 {
							rest := l[idx+len(tok):]
							rowNum := 0
							if strings.HasPrefix(rest, "#") {
								_, _ = fmt.Sscanf(rest[1:], "%d", &rowNum)
							}
							endTok := idx + len(tok) + 1
							for endTok < len(l) && l[endTok] >= '0' && l[endTok] <= '9' {
								endTok++
							}
							fm.line = l[:idx] + l[endTok:]
							fm.imgKey = sl.key
							fm.imgRow = rowNum
							fm.imgCols = sl.cols
							fm.imgRows = sl.rows
							break
						}
					}
				}
				fm.line = clampLineWidth(fm.line, w)
				flat = append(flat, fm)
			}
			spans = append(spans, msgEntrySpan{msgIdx: e.msgIdx, ts: msgs[e.msgIdx].TS, start: startLine, end: len(flat)})
		}
		if cache != nil {
			cache.valid = true
			cache.drawer = drawer
			cache.rev = m.msgCacheRev
			cache.width = w
			cache.lastRead = lastRead
			cache.flat = flat
			cache.spans = spans
		}
	}

	if top, ok := cache.takeHeldPosition(); ok && scrollTop != nil && *scrollTop >= 0 {
		*scrollTop = top
	}
	flat := cache.flat
	spans := cache.spans
	if len(spans) == 0 {
		empty := m.styles.subtle.Render("\n  No visible messages yet.")
		if maxScrollOut != nil {
			*maxScrollOut = 0
		}
		return lipgloss.NewStyle().Height(maxLines).Render(empty)
	}

	selEntryPos := len(spans) - 1
	for ei, sp := range spans {
		if sp.msgIdx == selIdx {
			selEntryPos = ei
			break
		}
	}

	total := len(flat)
	maxTop := total - maxLines
	if maxTop < 0 {
		maxTop = 0
	}
	if maxScrollOut != nil {
		*maxScrollOut = maxTop
	}

	top := maxTop
	if scrollTop != nil && *scrollTop >= 0 {
		top = *scrollTop
	}
	if top > maxTop {
		top = maxTop
	}
	if top < 0 {
		top = 0
	}

	if t != nil {
		cursor := t.cursorRow(flat)
		top = max(0, min(maxTop, min(cursor, max(top, cursor-maxLines+1))))
		t.cursorY = baseY + cursor - top
	}
	if !manualScroll {
		selSpan := spans[selEntryPos]
		if drawer.limit > 0 && selSpan.end-selSpan.start >= maxLines {
			top = selSpan.end - maxLines
		} else if selSpan.start < top {
			top = selSpan.start
		} else if selSpan.end > top+maxLines {
			if selSpan.end-selSpan.start >= maxLines {
				top = selSpan.start
			} else {
				top = selSpan.end - maxLines
			}
		}
		if top > maxTop {
			top = maxTop
		}
		if top < 0 {
			top = 0
		}
	}
	if scrollTop != nil {
		if top == maxTop && (*scrollTop < 0 || (!manualScroll && selEntryPos == len(spans)-1)) {
			*scrollTop = -1
		} else {
			*scrollTop = top
		}
	}

	endLine := top + maxLines
	if endLine > total {
		endLine = total
	}
	visible := flat[top:endLine]

	selPrefix := m.styles.msgSelected.Render("")
	if selPrefix == "" {
		selPrefix = "┃ "
	}
	clipRect := image.Rect(originX+2, baseY, originX+paneW-2, baseY+maxLines)
	seenImg := make(map[string]bool)
	allLines := make([]string, 0, maxLines)
	for row, fm := range visible {
		line := fm.line
		if t != nil && fm.copyRow != nil {
			line = t.highlight(line, *fm.copyRow)
		}
		if focused && fm.msgIdx == selIdx && !fm.isDivider {
			if strings.HasPrefix(line, "  ") {
				line = selPrefix + line[2:]
			} else {
				line = selPrefix + line
			}
		}
		allLines = append(allLines, line)
		if fm.avatarURL != "" {
			if av := m.avatars[fm.avatarURL]; av != nil && av.img != nil {
				clipCopy := clipRect
				m.frameImages = append(m.frameImages, tea.Image{
					Image:  av.img,
					Key:    "avatar:" + fm.avatarURL,
					X:      originX + 4,
					Y:      baseY + row,
					Width:  2,
					Height: 1,
					Clip:   &clipCopy,
				})
			}
		}
		if fm.imgKey != "" && !seenImg[fm.imgKey] {
			seenImg[fm.imgKey] = true
			if st := m.inlineImages[fm.imgKey]; st != nil && st.img != nil {
				imgY := baseY + row - fm.imgRow
				clipCopy := clipRect
				m.frameImages = append(m.frameImages, tea.Image{
					Image:  st.img,
					Key:    "inline:" + fm.imgKey,
					X:      originX + 4,
					Y:      imgY,
					Width:  fm.imgCols,
					Height: fm.imgRows,
					Clip:   &clipCopy,
				})
			}
		}
		if fm.msgIdx >= 0 {
			if hitY != nil {
				hitY[baseY+row] = fm.msgIdx
			}
			if fm.isThreadHint && threadHintY != nil {
				threadHintY[baseY+row] = fm.msgIdx
			}
		}
	}
	for len(allLines) < maxLines {
		allLines = append(allLines, "")
	}
	return strings.Join(allLines, "\n")
}

func (m *Model) renderCenteredRule(label string, w int, st lipgloss.Style) string {
	if w < 6 {
		return st.Render(ansi.Truncate(label, max(1, w), ""))
	}
	text := " " + label + " "
	tw := lipgloss.Width(text)
	if tw > w-4 {
		text = " " + ansi.Truncate(label, max(1, w-6), "…") + " "
		tw = lipgloss.Width(text)
	}
	side := (w - tw) / 2
	if side < 1 {
		side = 1
	}
	return st.Render(strings.Repeat("─", side) + text + strings.Repeat("─", side))
}

func (m *Model) renderComposer(w int, isThread bool) string {
	innerW := w - 4 // border(2) + padding(2)
	if innerW < 12 {
		innerW = 12
	}

	target := "conversation"
	if m.activeChan != nil && m.activeChan.DisplayName != "" {
		target = sanitizeTerminalText(m.activeChan.DisplayName)
	}
	placeholder := "Message " + target
	if isThread {
		placeholder = "Reply in thread…"
	}

	// If thread drawer is open, keep the background timeline pane's composer slim & quiet.
	if m.threadOpen && !isThread {
		hintLeft := m.styles.subtle.Render(placeholder)
		hintRight := m.styles.subtle.Render("Esc closes thread")
		gap := innerW - lipgloss.Width(hintLeft) - lipgloss.Width(hintRight)
		line := hintLeft
		if gap >= 2 {
			line = hintLeft + strings.Repeat(" ", gap) + hintRight
		}
		return m.styles.composerBox.Width(w).MaxWidth(w).Render(ansi.Truncate(line, innerW, "…"))
	}

	m.composer.Placeholder = placeholder
	m.composer.SetWidth(innerW)

	val := m.composer.Value()
	hasContent := strings.TrimSpace(val) != "" || len(m.pendingFiles) > 0
	isFocused := m.focus == focusComposer

	sendHint, saveHint, draftHint := "Enter sends", "Enter saves", "press Enter to send"
	if isFocused && m.vim.normal {
		sendHint, saveHint, draftHint = "i then Enter sends", "i then Enter saves", "i then Enter to send"
	}
	var banner string
	if len(m.pendingFiles) > 0 {
		names := make([]string, 0, len(m.pendingFiles))
		for _, fp := range m.pendingFiles {
			names = append(names, filepath.Base(fp))
		}
		banner = m.styles.draftBanner.Render("📎 "+strings.Join(names, ", ")+" — "+sendHint+" · Esc cancels") + "\n"
	} else if m.editingTS != "" {
		banner = m.styles.draftBanner.Render("✏️ Editing message — "+saveHint+" · Esc cancels") + "\n"
	} else if !m.acActive && m.composerEmojiHint() != "" {
		banner = m.styles.subtle.Render(ansi.Truncate(m.composerEmojiHint(), innerW, "…")) + "\n"
	} else if m.activeChan != nil {
		tts := ""
		if m.threadOpen {
			tts = m.threadTS
		}
		if d, ok := m.draftsByKey[m.activeChan.TeamID+"/"+m.activeChan.ID+"/"+tts]; ok && d.Source == "agent" {
			banner = m.styles.draftBanner.Render("🤖 Agent draft — review & "+draftHint) + "\n"
		}
	}

	// Compact single-line bar when blurred & empty; auto-growing 2..5 line editor when focused or non-empty.
	if !isFocused && !hasContent && banner == "" {
		left := m.styles.subtle.Render(placeholder)
		right := m.styles.subtle.Render("i to compose")
		gap := innerW - lipgloss.Width(left) - lipgloss.Width(right)
		line := left
		if gap >= 2 {
			line = left + strings.Repeat(" ", gap) + right
		}
		return m.styles.composerBox.Width(w).MaxWidth(w).Render(ansi.Truncate(line, innerW, "…"))
	}

	lineCount := strings.Count(val, "\n") + 1
	taH := 2
	if lineCount > 2 {
		taH = lineCount
		if taH > 5 {
			taH = 5
		}
	}
	m.composer.SetHeight(taH)
	if m.copyMode.active != nil {
		draft := m.composer
		draft.Blur()
		hint := m.styles.subtle.Render(ansi.Truncate("Draft paused · q to return", innerW, "…"))
		return m.styles.composerBox.Width(w).MaxWidth(w).Render(draft.View() + "\n" + hint)
	}

	// Sleek bottom toolbar inside the composer (like Slack's action bar).
	leftHints := m.styles.subtle.Render("Alt+E emoji · Ctrl+V paste image · drop files")
	var rightAction string
	if hasContent {
		rightAction = m.styles.subtle.Render("Alt+Enter ↵  ") + m.styles.composerSendOn.Render("Send ↵")
	} else {
		rightAction = m.styles.composerSend.Render("Alt+Enter newline · Esc cancel · Enter ↵")
	}
	if lipgloss.Width(leftHints)+lipgloss.Width(rightAction)+2 > innerW {
		leftHints = m.styles.subtle.Render("Alt+E emoji · Ctrl+V image")
	}
	gap := innerW - lipgloss.Width(leftHints) - lipgloss.Width(rightAction)
	toolbar := rightAction
	if gap >= 2 {
		toolbar = leftHints + strings.Repeat(" ", gap) + rightAction
	}
	if isFocused && m.vim.enabled {
		toolbar = m.styles.subtle.Render(m.vim.hint())
	}
	toolbar = ansi.Truncate(toolbar, innerW, "…")

	box := m.styles.composerBox
	if isFocused {
		box = m.styles.composerActive
	}
	compStr := box.Width(w).MaxWidth(w).Render(banner + m.composer.View() + "\n" + toolbar)
	if isFocused && m.acActive && len(m.acItems) > 0 {
		if popup := m.renderAutocompletePopup(w); popup != "" {
			return popup + "\n" + compStr
		}
	}
	return compStr
}

func (m *Model) composerEmojiHint() string {
	if m.focus != focusComposer {
		return ""
	}
	val := m.composer.Value()
	if val == "" {
		return ""
	}
	lastSpace := strings.LastIndexAny(val, " \t\n")
	word := val[lastSpace+1:]
	if len(word) < 2 || word[0] != ':' || strings.HasSuffix(word, ":") {
		return ""
	}
	hits := FilterEmojis(m.emojiCatalog, word[1:], 6)
	if len(hits) == 0 {
		return ""
	}
	parts := make([]string, 0, len(hits))
	for _, e := range hits {
		parts = append(parts, fmt.Sprintf("%s :%s:", e.Glyph, sanitizeTerminalText(e.Name)))
	}
	return "Emojis (Tab inserts · Alt+E picker): " + strings.Join(parts, "  ")
}

func (m *Model) emojiGridCols() int {
	if m.width >= 105 {
		return 3
	}
	if m.width >= 68 {
		return 2
	}
	return 1
}

func (m *Model) renderModal() string {
	m.modalItemHits = nil
	var content string
	// Track relative hit rectangles inside content; we'll offset them once centered!
	var relHits []clickRect

	switch m.modal {
	case modalMove:
		content, relHits = m.renderMove()
	case modalSectionEditor:
		content, relHits = m.renderSectionEditor()
	case modalHelp:
		verLine := fmt.Sprintf("slack-rex %s", version.Version)
		if m.daemonVersion != "" && m.daemonVersion != version.Version {
			verLine += fmt.Sprintf(" (daemon %s)", m.daemonVersion)
		}
		content = strings.Join([]string{
			m.styles.header.Render("slack-rex Keybindings & Mouse") + "  " + m.styles.subtle.Render(verLine),
			"",
			"  Mouse          Click sidebar tabs/channels, messages (2x click = thread), composer, emojis",
			"  u              Toggle sidebar: Unreads Only ↔ All Channels & DMs",
			"  / (sidebar)/F  Neovim-style live sidebar filter (fuzzy match, Esc clears)",
			"  s              Section actions in All (or right-click a sidebar header)",
			"  z / Space      Collapse or expand sidebar section (or click section header)",
			"  x / right-click Move a conversation to another section",
			"  Ctrl+K         Quick switcher across all channels & DMs",
			"  k / g          Up / top of loaded messages; near the top, older ones load (wheel too)",
			"  i / a          Focus message composer (Enter sends, Alt+Enter newline)",
			"  Tab            Autocomplete @user, #channel, :emoji: (or cycle panes)",
			"  Ctrl+E         Compose message in $EDITOR",
			"  /              Telescope Search (Hybrid/Local/Semantic/Slack Remote, Tab switches mode)",
			"  A / Ctrl+A     Agent Handoff: open interactive Claude/Codex/Agy split with full thread context + draft-back",
			"  T              Priority Triage Queue (ranked P0–P3 missed messages: e done · r reply · 1/2/3 ack · E sweep bots)",
			"  Z              Zen / Focus Mode (pause desktop notifications & Rex pills with timer + end-of-session Triage)",
			"  t / Enter      Open thread for selected message",
			"  + / =          Add a reaction (`+`) or toggle names (`=`, PgUp/PgDn for more)",
			"  Alt+E / Ctrl+O Visual emoji picker while composing (inserts emoji)",
			"  e / d          Edit or delete selected message",
			"  Ctrl+Y         Copy Slack link to the selected message or reply",
			"  y / Y          Yank (copy) message text (`y`) or link/quote (`Y`); or drag mouse to copy",
			"  o              Open link, Huddle, or attachment (OS opener / rex open)",
			"  v              Fullscreen image preview (Kitty Graphics or half-blocks fallback)",
			"  Ctrl+V / V     Paste screenshot directly from clipboard (macOS / Linux)",
			"  Ctrl+U / drop  Upload file path or drag-and-drop screenshot/file anywhere on pane",
			"  m              Mark channel read",
			"  M              Mute / unmute channel (syncs to Slack & hides from Unreads)",
			"  p / f          Pop out to Tab (`p`) or Floating Pane (`f`) [Rex/tmux/Zellij/Kitty]",
			"  b / B          Navigate Back (`b` / Alt+←) or Forward (`B` / Alt+→)",
			"  , / S          Open Settings screen (notifications, auto-update, cloud sync, copy-on-select)",
			"  [              Toggle sidebar    |   w   Cycle workspace",
			"  r              Refresh history   |   U   Update to latest release",
			"  q              Quit",
			"",
			m.styles.subtle.Render("Press Esc or click to close"),
		}, "\n")

	case modalSettings:
		content, relHits = m.renderSettingsModal()

	case modalZen:
		content, relHits = m.renderZenModal()

	case modalConfirmDelete:
		content = "Delete this Slack message?\n\n"
		if t := m.deleteTarget; t != nil {
			if t.author != "" {
				content += sanitizeTerminalText(t.author) + ": "
			}
			content += sanitizeTerminalText(singleLinePreviewStr(t.preview, 48)) + "\n\n"
		}
		content += "Press y / Enter to confirm, Esc to cancel."

	case modalConfirmQuit:
		stayBtn := m.styles.tabActive.Render(" Stay (Esc / n) ")
		quitBtn := m.styles.errorText.Render(" [ Quit (y / Enter) ] ")
		rowY := 3
		sw := lipgloss.Width(stayBtn)
		qw := lipgloss.Width(quitBtn)
		relHits = append(relHits,
			clickRect{x1: 0, y1: rowY, x2: sw, y2: rowY + 1, idx: 0},
			clickRect{x1: sw + 2, y1: rowY, x2: sw + 2 + qw, y2: rowY + 1, idx: 1},
		)
		content = strings.Join([]string{
			m.styles.header.Render("Quit slack-rex?"),
			m.styles.subtle.Render("Your background daemon stays running, or press Stay to keep chatting."),
			"",
			stayBtn + "  " + quitBtn,
		}, "\n")

	case modalSwitcher:
		filtered := m.filteredChannels(m.modalInput.Value())
		lines := []string{m.styles.header.Render("Quick Switcher"), m.modalInput.View(), ""}
		for i, c := range filtered {
			badge := ""
			if c.MentionCount > 0 {
				badge = fmt.Sprintf(" @%d", c.MentionCount)
			} else if c.UnreadCount > 0 && !c.IsMuted {
				badge = fmt.Sprintf(" (%d)", c.UnreadCount)
			}
			row := fmt.Sprintf("%-26s%s  %s", sanitizeTerminalText(c.DisplayName), badge, m.styles.subtle.Render(sanitizeTerminalText(c.TeamName)))
			rowY := len(lines)
			relHits = append(relHits, clickRect{x1: 0, y1: rowY, x2: 60, y2: rowY + 1, idx: i})
			if i == m.switcherIdx {
				lines = append(lines, m.styles.itemSelected.Render(row))
			} else {
				lines = append(lines, row)
			}
		}
		content = strings.Join(lines, "\n")

	case modalSearch:
		content, relHits = m.renderSearchModal()

	case modalReact:
		title := "😀 React with Emoji"
		if m.emojiForInsert {
			title = "😀 Insert Emoji"
		}
		cols := m.emojiGridCols()
		filtered := FilterEmojis(m.emojiCatalog, m.modalInput.Value(), 120)
		cellW := 24
		maxVisRows := 10
		if m.height < 26 {
			maxVisRows = 6
		}
		selRow := 0
		if cols > 0 {
			selRow = m.emojiIdx / cols
		}
		startRow := 0
		if selRow >= maxVisRows {
			startRow = selRow - maxVisRows + 1
		}
		totalRows := (len(filtered) + cols - 1) / cols
		endRow := startRow + maxVisRows
		if endRow > totalRows {
			endRow = totalRows
		}

		customCount := 0
		for _, e := range m.emojiCatalog {
			if e.IsCustom {
				customCount++
			}
		}
		subtitle := fmt.Sprintf("%d standard + %d workspace emojis · click or arrows · type to filter · Enter pick", len(m.emojiCatalog)-customCount, customCount)
		lines := []string{
			m.styles.header.Render(title),
			m.styles.subtle.Render(subtitle),
			m.modalInput.View(),
			"",
		}
		if len(filtered) == 0 {
			lines = append(lines, m.styles.subtle.Render("No matching emojis"))
		} else {
			for r := startRow; r < endRow; r++ {
				rowY := len(lines)
				var rowCells []string
				for c := 0; c < cols; c++ {
					idx := r*cols + c
					if idx >= len(filtered) {
						rowCells = append(rowCells, strings.Repeat(" ", cellW))
						continue
					}
					e := filtered[idx]
					name := ansi.Truncate(sanitizeTerminalText(e.Name), cellW-5, "…")
					glyph := e.Glyph
					if e.IsCustom {
						if rendered := LookupEmoji(sanitizeTerminalText(e.Name)); !strings.HasPrefix(rendered, ":") {
							glyph = rendered
						}
					}
					cell := fmt.Sprintf(" %s %s", glyph, name)
					cellX := c * (cellW + 1)
					relHits = append(relHits, clickRect{x1: cellX, y1: rowY, x2: cellX + cellW, y2: rowY + 1, idx: idx})
					if idx == m.emojiIdx {
						rowCells = append(rowCells, m.styles.itemSelected.Width(cellW).Render(cell))
					} else {
						rowCells = append(rowCells, lipgloss.NewStyle().Width(cellW).Render(cell))
					}
				}
				lines = append(lines, strings.Join(rowCells, " "))
			}
		}
		content = strings.Join(lines, "\n")

	case modalUpload:
		content = m.styles.header.Render("Upload File") + "\n\n" + m.modalInput.View() + "\n\n" + m.styles.subtle.Render("Tip: You can also drag-and-drop any file onto the Rex pane, or press Ctrl+V to paste a screenshot.")

	case modalImagePreview:
		pCols := m.previewCols
		pRows := m.previewRows
		if pCols < 10 {
			pCols = 40
		}
		if pRows < 4 {
			pRows = 12
		}
		spacerLine := strings.Repeat(" ", pCols)
		spacer := strings.Repeat(spacerLine+"\n", pRows-1) + spacerLine
		content = m.styles.header.Render("Image Preview: "+sanitizeTerminalText(m.previewName)) + "\n\n" + spacer + "\n\n" + m.styles.subtle.Render("Press o to open full-res via `rex open`, or click/Esc to close")
	}

	box := m.styles.modal.Render(content)
	boxW := lipgloss.Width(box)
	boxH := lipgloss.Height(box)
	offX := (m.width - boxW) / 2
	offY := (m.height - boxH) / 2
	if offX < 0 {
		offX = 0
	}
	if offY < 0 {
		offY = 0
	}
	m.modalBoxRect = clickRect{x1: offX, y1: offY, x2: offX + boxW, y2: offY + boxH}
	if m.modal == modalImagePreview && m.previewImg != nil {
		// Modal border(1) + padding(left=2, top=1) + header(1) + blank(1) = (offX+3, offY+4).
		m.frameImages = append(m.frameImages, tea.Image{
			Image:  m.previewImg,
			Key:    "zoom:" + m.previewPath,
			X:      offX + 3,
			Y:      offY + 4,
			Width:  m.previewCols,
			Height: m.previewRows,
		})
	}
	// Modal border (1) + padding (left=2, top=1) = content starts at (offX+3, offY+2).
	for _, r := range relHits {
		m.modalItemHits = append(m.modalItemHits, clickRect{
			x1:  offX + 3 + r.x1,
			y1:  offY + 2 + r.y1,
			x2:  offX + 3 + r.x2,
			y2:  offY + 2 + r.y2,
			idx: r.idx,
		})
	}
	return lipgloss.Place(m.width, m.height, lipgloss.Center, lipgloss.Center, box)
}

// Run launches the Bubble Tea v2 program (Ultraviolet double-buffered framebuffer + DEC 2026 sync).
func Run(opts Options) error {
	copyKey := strings.ToLower(strings.TrimSpace(os.Getenv("SLACK_REX_COPY_KEY")))
	if !validCopyKey(copyKey) {
		return fmt.Errorf("invalid SLACK_REX_COPY_KEY: use a function key or a Ctrl/Alt letter, optionally followed by a letter")
	}
	m := NewModel(opts)
	m.copyKey = copyKey
	m.copyAction = os.Getenv("SLACK_REX_COPY_ACTION")
	m.copyActionKeys = strings.Fields(os.Getenv("SLACK_REX_COPY_ACTION_KEYS"))
	m.vim.enabled = os.Getenv("SLACK_REX_VIM") == "1"
	defer m.Close()
	p := tea.NewProgram(m)
	_, err := p.Run()
	return err
}
