package cc

import (
	"encoding/json"
	"net/http"
	"strings"
	"sync"
	"time"

	"tapit/protocol/question"
	"tapit/protocol/session"
)

const engineTTL = 5 * time.Second
const commandTimeout = 4900 * time.Millisecond

type turn struct {
	TID                 string `json:"tid"`
	State               string `json:"state"`
	Step                int    `json:"step"`
	Snapshot            bool   `json:"snapshot,omitempty"`
	ApprovalExpired     bool   `json:"approvalExpired,omitempty"`
	ExpiredCall         string `json:"expiredCall,omitempty"`
	ContinuationBlocked bool   `json:"continuationBlocked,omitempty"`
}
type event struct {
	CreatedCheckout                                       *desktopCatalogRow
	CheckoutSID                                           string
	Panel                                                 *panelReport
	CommandList                                           *commandList
	CommandResult                                         *commandReceipt
	PromptSuggestion                                      *nativePrompt
	PromptSignals                                         promptSignals
	CanPromptSuggestion                                   bool
	TurnEffort, FirstStage                                string
	Delivered                                             map[int][]string
	Widgets                                               map[int][]string
	TaskReports                                           []taskReport
	TaskReceipt                                           *taskReceipt
	InputImage                                            *historyImageChunk
	historyImages                                         map[int][]session.InputImage
	Management                                            *managementReport
	Managed                                               *managementReceipt
	DesktopRows                                           []desktopCatalogRow `json:"desktopRows,omitempty"`
	SideChats                                             []desktopEdge       `json:"sideChats,omitempty"`
	ChildChats                                            []desktopEdge       `json:"childChats,omitempty"`
	ChildCatalog                                          bool                `json:"childCatalog,omitempty"`
	SideCatalog                                           bool                `json:"sideCatalog,omitempty"`
	CanSteer                                              bool                `json:"canSteer,omitempty"`
	CanPanel                                              bool                `json:"canPanel,omitempty"`
	CanCommands                                           bool                `json:"canCommands,omitempty"`
	DesktopWait                                           bool                `json:"desktopWait,omitempty"`
	CLIInput                                              json.RawMessage
	Launch                                                string
	ID, SID, Project, Key, TID, Call, Path, Content, Text string
	Self                                                  *session.Info
	Rows                                                  []session.Info
	Models                                                []session.Model
	ModelState                                            *modelReport
	CreateTargets                                         *[]string
	CreationNotes                                         map[string]string
	StartModels                                           []session.Model
	GatewayLevels                                         []string
	Page                                                  *session.Page
	Created                                               *session.Info
	Turn                                                  *turn
	Mode                                                  *modeReport
	Question                                              *questionReport
	Timeline                                              *timelineReport
	Context                                               *contextReport
	RateLimits                                            []rateLimit
	Repair                                                []deltaRepair
	Seq                                                   int
	Truncated                                             bool
	Command                                               bool
	Edit                                                  bool
	Read, WebFetch, OutsideSandbox                        bool
	nativeScope                                           nativeProposal
	Old                                                   string
	HostManaged                                           bool
	PendingCall                                           string
	NativePending, NativeIdle                             bool
	nativeBinding                                         string // set by the verified local callback only
	Review                                                *reviewReport
	StopAll                                               bool
	OK                                                    bool
	NotSubmitted                                          bool
	localErr                                              error
	peerPID                                               int // Unix transport only. Never supplied by JSON.
}
type command struct {
	Worktree      *session.Worktree `json:"worktree,omitempty"`
	composer      *composerDispatch
	Task          *taskReceipt `json:"task,omitempty"`
	suggested     *taskDispatch
	Process       bool            `json:"process,omitempty"`
	SteerPosition bool            `json:"steerPosition,omitempty"`
	InputImages   bool            `json:"inputImages,omitempty"`
	Management    *session.Manage `json:"management,omitempty"`
	management    *managementBinding
	Suggestion    string           `json:"suggestion,omitempty"`
	Key           string           `json:"key"`
	ID            string           `json:"id"`
	SID           string           `json:"sid"`
	Op            string           `json:"op"`
	Mode          string           `json:"mode,omitempty"`
	Previous      string           `json:"previous,omitempty"`
	PreviousLevel string           `json:"previousLevel,omitempty"`
	Text          string           `json:"text,omitempty"`
	TID           string           `json:"tid,omitempty"`
	Model         string           `json:"model,omitempty"`
	Effort        string           `json:"effort,omitempty"`
	FirstGate     bool             `json:"firstGate,omitempty"`
	FirstTitle    string           `json:"firstTitle,omitempty"`
	Project       string           `json:"project,omitempty"`
	Limit         int              `json:"limit,omitempty"`
	Before        int              `json:"before,omitempty"`
	Answer        *question.Answer `json:"answer,omitempty"`
	Token         string           `json:"token,omitempty"`
	Version       uint64           `json:"version,omitempty"`
	ticket        string
	confirming    bool
	reply         chan event
	taken         bool
	preparing     bool
	start         *startBinding
	first         *firstStart
}

func (c *command) modeCall() bool { return c.Op == "enterPlan" || c.Op == "desktopMode" }

type engine struct {
	taskOffers    map[string]taskOffer
	management    map[string]managementOffer
	canSteer      bool
	canPanel      bool
	sideCatalog   bool
	childCatalog  bool
	refreshIndex  bool
	canCommands   bool
	desktopWait   desktopWaitState
	native        nativeReviewState
	sid, project  string
	seen          time.Time
	mode          observedMode
	exitOffer     *planExitOffer
	exit          *planExit
	planReceipt   planReceipt // last completed native decision on this engine
	models        []session.Model
	localCatalog  bool
	selection     modelReport
	modelTicket   string
	startModels   []session.Model
	createTargets []string
	creationNotes map[string]string
	startEpoch    string
	current       turn
	observations  engineObservations
	subscription  subscriptionReading
	replyText
	job              *command
	history          *historySlot
	ask              *challenge
	preparingReview  bool
	reviewGeneration uint64
	question         *pendingQuestion
	stopAll          bool

	canPromptSuggestion bool
	promptSignals       promptSignals
	promptSuggestion    nativePrompt
	promptShown         time.Time
}
type bridge struct {
	taskClaims      map[string]int64
	managing        map[string]*command
	pendingDeletes  map[string]pendingDeletion
	recentlyManaged map[string]time.Time

	magpie     magpieCatalog
	recovery   desktopRecovery
	discovered desktopDiscovery
	dormant    map[string]string
	lastHints  []byte
	initial    initialIndex
	rootCheck  catalogCheck
	cli        cliPool
	cfg        settings
	mu         sync.Mutex
	catalogMu  sync.Mutex // serializes disk snapshots, never acquired under mu
	srv        *http.Server
	serveDone  chan struct{}
	engines    map[string]*engine
	planSeen   map[string]struct{}
	index      map[string]session.Info
	nested     map[string]chatLink // verified catalog child -> parent, never an access grant
	order      []string
	opening    map[string]time.Time
	created    map[string]string // Desktop ID to original target, even across index refreshes.
	starts     CreationAttempts  // Counters for this local bridge lifetime only, guarded by mu.
	parents    map[string][]parentOffer
	indexed    time.Time
	stopped    bool
	retiring   map[string]*reviewGuard
	retired    []*reviewGuard
}

func (e *engine) clear() {
	e.promptSuggestion = nativePrompt{}
	e.invalidateHistory()
	e.desktopWait = desktopWaitState{}
	e.clearPlanExit()
	if e.job != nil {
		e.job.reply <- event{}
		e.job = nil
	}
	e.reject()
	e.question = nil
}

func (b *bridge) dispatch(op string, v event) any {
	if op == "/index" || op == "/desktop/projects" {
		b.catalogMu.Lock()
		defer b.catalogMu.Unlock()
	}
	b.mu.Lock()
	if (op == "/end" || op == "/turn" || op == "/poll") && !b.restoreContinuation(&v) {
		b.unlockReviews()
		return nil
	}
	result := b.handle(op, v)
	b.unlockReviews()
	if op == "/index" && result != nil {
		b.storeDesktopHints(v.Rows)
	}
	return result
}

// Caller holds b.mu. A completed transaction drains retired marker
// cleanup after releasing the lock, before acknowledging the host.
func (b *bridge) handle(op string, v event) any {
	if b.stopped {
		return nil
	}
	if op == "/desktop/projects" {
		if !b.cfg.UserPlugin || !b.cfg.DiscoverProjects || !localID.MatchString(v.ID) || v.Launch != "" {
			return nil
		}
		return b.discoverDesktop(v)
	}
	if op == "/poll" && v.ID == "" {
		return struct{}{}
	}
	co := b.discovered.checkouts[v.ID]
	if co.awaiting {
		// Only /desktop/projects above can prove a restored workspace.
		if op == "/poll" {
			return map[string]bool{"refresh": true}
		}
		return nil
	}
	if co.pid != 0 && co.pid != v.peerPID {
		return nil
	}
	if isCLI(v.ID) {
		if !b.validChild(v) || op == "/index" {
			return nil
		}
		if op == "/catalog" {
			run := b.cli.running[v.ID]
			if !run.spec.Probe {
				return nil
			}
			select {
			case run.catalog <- modelCatalog(v.Models):
			default:
			}
			return struct{}{}
		}
		if b.cli.running[v.ID].spec.Probe {
			return nil
		}
		if op == "/cli-check" {
			return b.recordCheck(v)
		}
	} else if !localID.MatchString(v.ID) || v.Launch != "" {
		return nil
	}
	if op == "/first/claim" || op == "/first/release" || op == "/first/step" || op == "/first/cancel" {
		return b.firstMessage(op, v)
	}
	e := b.engines[v.ID]
	if op == "/index" {
		if len(v.Rows) < 1 || len(v.Rows) > maxDesktopRows || v.Rows[0].ID != v.ID || v.Rows[0].Project != v.Project || !b.accepts(v.Rows[0]) {
			return nil
		}
		b.replace(v.Rows)
		b.indexChats(v.Rows, v.SideChats, v.ChildChats)
		b.observeRoots(v)
		clear(b.dormant)
		return struct{}{}
	}
	if op == "/poll" && v.Self != nil && v.Self.ID == v.ID && v.Self.Project == v.Project {
		if b.cfg.DiscoverProjects && (v.Path != "" || co.pid != 0) && !b.matchDesktopPoll(v) {
			return map[string]bool{"refresh": true}
		}
		unlisted := b.index[v.ID].ID == "" && !b.indexed.IsZero()
		e = b.bindEngine(*v.Self, v.SID)
		if e == nil {
			return nil
		}
		if a := e.ask; a != nil && a.req.HostManaged && a.nativeBinding == "" {
			if a.control != nil {
				a.control.poll(v, a)
			} else if v.PendingCall == a.req.CallID {
				a.observed = true
			} else if a.observed {
				a.finish("deny")
				a.delivered = true
			}
		}
		e.mode.observe(v.Mode, b.cfg)
		b.observeManagement(e, v)
		e.canSteer = !isCLI(v.ID) && v.CanSteer
		e.canCommands = !isCLI(v.ID) && v.CanCommands
		e.canPanel = v.CanPanel
		e.sideCatalog = v.SideCatalog && !isCLI(v.ID)
		e.childCatalog = v.ChildCatalog && !isCLI(v.ID)
		if unlisted && e.sideCatalog && e.childCatalog && b.created[v.ID] == "" {
			b.recheckRoot(v.ID)
		}
		if isCLI(v.ID) {
			v.StartModels = nil
			if v.ModelState != nil {
				v.ModelState.Writable = false
			}
		}
		e.creationNotes = nil
		if !isCLI(v.ID) && b.cfg.Create && v.CreateTargets != nil && len(v.CreationNotes) > 0 {
			e.creationNotes = make(map[string]string)
			for id, state := range v.CreationNotes {
				if _, ok := b.project(id); ok && checkState(state) && state != "ready" {
					e.creationNotes[id] = state
				}
			}
		}
		e.createTargets = nil
		if v.CreateTargets != nil {
			e.createTargets = []string{}
			seen := make(map[string]bool)
			for _, id := range *v.CreateTargets {
				if seen[id] {
					continue
				}
				seen[id] = true
				if _, ok := b.project(id); ok {
					e.createTargets = append(e.createTargets, id)
				}
			}
		}
		if v.ModelState != nil && (!b.cfg.UserPlugin || !b.cfg.Create) {
			sample := *v.ModelState
			sample.FirstGate = false
			v.ModelState = &sample
		}
		gatewayLevels := b.observeMagpie(&v)
		e.localCatalog = len(gatewayLevels) > 0
		e.observeModels(v)
		e.startModels = nil
		if b.cfg.Create {
			e.startModels = e.firstModels(v.StartModels)
		}
		e.stopAll = b.cfg.StopAll && v.StopAll
		if v.Turn != nil && (e.current.TID == "" || e.current.TID == v.Turn.TID && e.current.State == "running") {
			e.update(*v.Turn)
		}
		b.observeTelemetry(e, v)
		if v.RateLimits != nil {
			e.subscription = subscriptionSample(v.RateLimits, e.seen)
		}
		if !isCLI(v.ID) && b.nativeReviewsEnabled() {
			if e.native.pid > 1 && e.native.pid != v.peerPID {
				e.invalidateHistory()
			}
			b.observeNativeReview(e, v)
			if a := e.ask; a != nil && a.nativeBinding != "" && !e.matchesNativeReview(a) {
				e.reject()
			}
		}
		if r := b.cli.running[v.ID]; r != nil && e.current.TID != "" {
			r.first = false
		}
		e.observeQuestion(v)
		e.observePromptSuggestion(v)
		b.observeDesktopWait(e, v)
		if exit := b.pollPlanExit(e, v); exit != nil {
			return exit
		}
		if out := b.pollCommand(e, v); out != nil {
			return out
		}
		out := map[string]any{"refresh": e.refreshIndex || time.Since(b.indexed) > 12*time.Second}
		e.refreshIndex = false
		if e.canPromptSuggestion {
			out["promptEpoch"] = e.startEpoch
		}
		if len(gatewayLevels) > 0 {
			out["gatewayLevels"] = gatewayLevels
		}
		if b.desktopWaitEnabled() && !isCLI(v.ID) && v.peerPID > 1 && planHookUUID(v.SID) {
			out["desktopWait"] = true
		}
		if !isCLI(v.ID) && b.nativeReviewsEnabled() && v.peerPID > 1 {
			out["nativeReviews"] = true
			if b.cfg.hasApprovalScopes() && b.boundProject(v.Project) != nil && !b.desktopCheckout(v.ID) {
				out["nativeScopes"] = true
			}
		}
		if r := v.Question; r != nil && r.DraftID != nil && *r.DraftID == "" && e.hasQuestion() &&
			e.question.token == r.Token && e.question.req.CallID == r.Call && e.question.req.TurnID == r.TID {
			if id, ok := strings.CutPrefix(e.question.req.QuestionID, questionDraftPrefix); ok {
				out["questionDraft"] = id
			}
		}
		if !isCLI(v.ID) && (b.cfg.WriteRoot != "" || b.cfg.EditRoot != "") {
			out["reviewPrompts"] = true
		}
		if e.current.Snapshot && !e.finalized && e.current.State != "running" {
			if e.replays < 3 {
				e.replays++
				out["replay"] = e.current.TID
			} else {
				// Do not wait indefinitely or present a partial response as whole.
				e.finishReply(event{Turn: &e.current, Truncated: true})
			}
		}
		return out
	}
	if op == "/ack" && b.settlePendingDelete(e, v) {
		return struct{}{}
	}
	if e == nil || e.sid != v.SID || e.project != v.Project {
		return nil
	}
	switch op {
	case "/first/worktree":
		return b.confirmStartCheckout(e, v)
	case "/composer/arm":
		return b.armComposer(e, v)
	case "/history/image":
		return b.receiveHistoryImage(e, v)
	case "/manage/arm":
		return b.armManagement(e, v)
	case "/manage/confirm":
		return b.confirmDeletion(e, v)
	case "/task/arm":
		return b.armSuggested(e, v)
	case "/native-stage", "/native-close":
		return b.nativeReviewEvent(e, v, op)
	case "/plan/arm", "/plan/done":
		return b.planEvent(op, v, e)
	case "/review-close":
		// The native host answered first or the tool was cancelled. A delayed
		// notification cannot clear a newer call with the same tool input.
		a := e.ask
		if isCLI(v.ID) || a == nil || a.recovery == nil || v.Review == nil || v.Review.Received != "" ||
			e.current.TID != v.TID || !a.matches(v) {
			return nil
		}
		e.reject()
	case "/turn", "/end":
		if v.Turn == nil || v.Turn.TID == "" {
			return nil
		}
		if op == "/end" && (e.current.TID != "" && e.current.TID != v.Turn.TID ||
			v.Turn.State != "completed" && v.Turn.State != "cancelled" && v.Turn.State != "failed") {
			return nil
		}
		if op == "/turn" {
			e.promptSuggestion = nativePrompt{}
			if v.peerPID != e.desktopWait.pid {
				e.desktopWait = desktopWaitState{}
			}
			e.native.awaitingIdle = false
			if v.peerPID > 1 && v.peerPID != e.native.pid {
				if e.native.pid > 1 {
					e.invalidateHistory()
				}
				e.resetNativeCall()
				e.native = nativeReviewState{pid: v.peerPID}
			}
		}
		e.update(*v.Turn)
		if r := b.cli.running[v.ID]; r != nil {
			r.first = false
		}
		if op == "/end" {
			b.observeTelemetry(e, v)
			e.finishReply(v)
		}
	case "/delta":
		if v.TID != e.current.TID || e.current.State != "running" || !e.appendReply(v) {
			return nil
		}
		e.desktopWait = desktopWaitState{}
	case "/ack":
		return b.acknowledge(e, v)
	default:
		return nil
	}
	return struct{}{}
}
