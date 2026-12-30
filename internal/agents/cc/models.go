package cc

import (
	"context"
	"reflect"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/google/uuid"

	"tapit/protocol/model"
	"tapit/protocol/session"
)

type modelReport struct {
	Model, Effort string
	Writable      bool
	FirstGate     bool
	Worktree      bool
	GatewayRoute  bool
	// A level omitted for an inherited one-turn override is still available
	// to a new session that explicitly applies it before its first turn.
	StartExtra string
	// Private Mod heartbeat only. An explicit project offer is required
	// for a different workspace, independently of the model catalog.
	StartProjects    []string
	StartPermissions []string
}

func (e *engine) observeModels(v event) {
	rows := modelCatalog(v.Models)
	var state modelReport
	if sample := v.ModelState; sample != nil && safeModelID(sample.Model) {
		state.Model = sample.Model
		if !isCLI(v.ID) {
			state.StartProjects = slices.Clone(sample.StartProjects)
			state.FirstGate = sample.FirstGate && v.CreateTargets != nil && offered(rows, sample.Model, "")
			if state.FirstGate {
				state.Worktree = sample.Worktree
				for _, m := range desktopModes {
					if slices.Contains(sample.StartPermissions, m) {
						state.StartPermissions = append(state.StartPermissions, m)
					}
				}
			}
			if state.FirstGate && sample.Effort == "" && slices.Contains(effortLevels, sample.StartExtra) {
				state.StartExtra = sample.StartExtra
			}
		}
		if slices.Contains(effortLevels, sample.Effort) {
			state.Effort = sample.Effort
		}
		canChoose := offered(rows, state.Model, state.Effort)
		if customModelID(state.Model) && offered(rows, state.Model, "") {
			// Unknown custom models have no effort rail. The Mod still checks
			// both native tools before authorizing a model-only switch.
			canChoose = true
		}
		state.Writable = sample.Writable && state.Effort != "" && canChoose && (len(rows) > 1 || len(rows) == 1 && len(rows[0].Efforts) > 1)
	}
	if !reflect.DeepEqual(e.selection, state) || !reflect.DeepEqual(rows, e.models) {
		e.modelTicket = ""
	}
	e.models, e.selection = rows, state
	if state.Writable && e.modelTicket == "" {
		e.modelTicket = uuid.NewString()
	}
}

func (e *engine) writableModel() bool {
	return e.selection.Writable && e.modelTicket != "" && time.Since(e.seen) <= modeTTL && e.current.State != "running" &&
		(e.ask == nil || !e.ask.open()) && !e.hasQuestion()
}
func (e *engine) canSelect(c command) bool {
	if !e.writableModel() || c.ticket != e.modelTicket || !e.allows(c.Model, c.Effort) {
		return false
	}
	if c.Model != e.selection.Model {
		return c.Model != "" && c.Effort == ""
	}
	return c.Effort != "" && c.Effort != e.selection.Effort
}
func (b *bridge) ModelSettings(ctx context.Context, q model.Read) (model.Snapshot, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	e := b.live(q.SessionID)
	if ctx.Err() != nil || !q.Valid() || e == nil || time.Since(e.seen) > modeTTL {
		return model.Snapshot{}, errInactive
	}
	out := model.Snapshot{SessionID: q.SessionID, Models: b.displayModels(modelCatalog(e.models), e.localCatalog), Model: e.selection.Model, Effort: e.selection.Effort}
	if e.job == nil && e.writableModel() {
		out.Writable = true
		out.Revision = e.modelTicket
	}
	return out, nil
}
func (b *bridge) SetModelSettings(ctx context.Context, q model.Set) (model.Snapshot, error) {
	if !q.Valid() {
		return model.Snapshot{}, errInactive
	}
	_, err := b.call(ctx, q.SessionID, command{Op: "desktopModel", ticket: q.Revision, Model: q.Model, Effort: q.Effort})
	if err != nil {
		return model.Snapshot{}, err
	}
	state, err := b.ModelSettings(ctx, model.Read{SessionID: q.SessionID})
	if err != nil || state.Model != q.Model || q.Effort != "" && state.Effort != q.Effort {
		return model.Snapshot{}, errInactive
	}
	return state, nil
}

var modelID = regexp.MustCompile(`^(?:sonnet|opus|haiku|fable|best|opusplan|claude-(?:sonnet|opus|haiku|fable)-[0-9]+(?:-[0-9]+)*)(?:\[1m\])?$`)

// A short provider/model slug, never a URL, filesystem path, account name,
// raw settings label, token-like value or a replacement for a reserved ID.
// Keep the route verbatim. Numeric variants such as @500k are part of
// the deployment name. Only the final [1m] is a Desktop context marker.
var modelSlug = regexp.MustCompile(`^(?:[A-Za-z][A-Za-z0-9_-]*/)?[A-Za-z][A-Za-z0-9_+-]*(?:\.[0-9][A-Za-z0-9_+-]*)*(?:@[0-9][A-Za-z0-9_+-]*)?$`)
var reservedFamily = regexp.MustCompile(`(?i)^claude-(?:sonnet|opus|haiku|fable)-`)
var privateModel = regexp.MustCompile(`(?i)(?:^|/)(?:https?|file|ftp|localhost|default|inherit|private|auth|oauth|sk|pk|gh[pousr]|xox[a-z])(?:[/_.@+-]|$)|^(?:AKIA|ASIA|github_pat)|bearer|password|passwd|secret|token|credential|api[-_]?key|private[-_]?key|[a-z0-9]{21}`)

// Keep the provider's exact routing prefix. Do not accept arbitrary dotted
// names, host names, or ARNs as new model formats.
var bedrockModel = regexp.MustCompile(`^bedrock/(?:us|eu|apac|global)\.anthropic\.claude-(?:sonnet|opus|haiku|fable)-[0-9]+(?:-[0-9]+)*$`)

// A declared gateway pool may also name a Claude family. Keep both the
// namespace and the leaf bounded so a general three-part path won't match.
var pooledModel = regexp.MustCompile(`^gateway/[a-z][a-z0-9_-]{1,19}/(?:sonnet|opus|haiku|fable)$`)

func builtinAlias(id string) bool {
	return modelID.MatchString(id) && !fixedModel.MatchString(id)
}

var versionedClaude = regexp.MustCompile(`^(?:[a-zA-Z][a-zA-Z0-9_-]*/)?claude-(opus|sonnet|haiku|fable)-([0-9]{1,2})(?:[.-]([0-9]{1,2}))?(?:-[0-9]{8})?(?:-1m)?(?:\[1m\])?$`)

// A family name alone cannot tell us the version. Resolve it only from a
// concrete deployment, never the installed client version or a guess.
func concreteClaudeName(id, label string) string {
	match := versionedClaude.FindStringSubmatch(id)
	if match == nil {
		return label
	}
	version := match[2]
	if match[3] != "" {
		version += "." + match[3]
	}
	title, provider, _ := strings.Cut(label, " · ")
	if !strings.EqualFold(title, id) && strings.Contains(title, version) {
		return label
	}
	if strings.HasSuffix(id, "[1m]") || strings.HasSuffix(id, "-1m") {
		version += " [1m]"
	}
	if prefix, _, ok := strings.Cut(id, "/"); ok && provider == "" {
		provider = prefix
	}
	name := "Claude " + strings.ToUpper(match[1][:1]) + match[1][1:] + " " + version
	if provider != "" {
		name += " · " + provider
	}
	return name
}

func customModelID(id string) bool {
	// The official extended-context marker is part of the ID on the wire.
	// Check the bare slug against the same privacy rules, not a bracket glob.
	base := strings.TrimSuffix(id, "[1m]")
	return len(id) >= 2 && len(id) <= 80 && !modelID.MatchString(id) &&
		(modelSlug.MatchString(base) || bedrockModel.MatchString(base) || pooledModel.MatchString(base) || magpieAlias.MatchString(id)) &&
		!reservedFamily.MatchString(base) && !privateModel.MatchString(base)
}
func safeModelID(id string) bool {
	return len(id) <= 80 && (modelID.MatchString(id) || customModelID(id))
}

var effortLevels = []string{"low", "medium", "high", "xhigh", "max"}

func modelCatalog(rows []session.Model) []session.Model {
	seen := make(map[string]bool)
	var out []session.Model
	for _, m := range rows {
		if seen[m.ID] || !safeModelID(m.ID) || len(m.Efforts) > len(effortLevels) {
			return nil
		}
		seen[m.ID] = true
		m.Name = m.ID
		if modelID.MatchString(m.ID) {
			m.Name = strings.ToUpper(m.ID[:1]) + m.ID[1:]
		}
		m.Name = concreteClaudeName(m.ID, m.Name)
		levels := []string{}
		for _, v := range effortLevels {
			if slices.Contains(m.Efforts, v) {
				levels = append(levels, v)
			}
		}
		if len(levels) != len(m.Efforts) {
			return nil
		}
		m.Efforts = levels
		out = append(out, m)
	}
	return out
}

func (e *engine) allows(id, level string) bool {
	return offered(e.models, id, level)
}

func offered(models []session.Model, id, level string) bool {
	if id == "" {
		return level == ""
	}
	for _, m := range models {
		if m.ID == id {
			return level == "" || slices.Contains(m.Efforts, level)
		}
	}
	return false
}

type parentOffer struct {
	id, project, epoch, model, effort string
	firstGate                         bool
	models                            []session.Model
}

// Desktop accepts only the same family or a cheaper family. Do not
// approximate a routing alias (best, opusplan), custom ID or context variant.
var fixedModel = regexp.MustCompile(`^claude-(sonnet|opus|haiku|fable)-[0-9]+(-[0-9]+)*(\[1m\])?$`)

func firstFamily(id string) string {
	if id == "sonnet" || id == "haiku" {
		return id
	}
	if !fixedModel.MatchString(id) {
		return ""
	}
	return strings.SplitN(id, "-", 3)[1]
}

func permittedFirst(parent, target string) bool {
	family, choice := firstFamily(parent), firstFamily(target)
	if family == "" || choice == "" || !fixedModel.MatchString(parent) {
		return false
	}
	if family == choice {
		return fixedModel.MatchString(target)
	}
	return family == "opus" && (choice == "sonnet" || choice == "haiku") || family == "sonnet" && choice == "haiku"
}

func matchesFirstModel(expected, actual string) bool {
	if expected == actual {
		return true
	}
	return (expected == "sonnet" || expected == "haiku") && fixedModel.MatchString(actual) && firstFamily(actual) == expected
}

func (e *engine) firstModels(rows []session.Model) []session.Model {
	list := modelCatalog(rows)
	if e.selection.FirstGate {
		// The detached target independently confirms the exact selection
		// before the first prompt is delivered. Never expand the live menu.
		for _, m := range list {
			if !e.allows(m.ID, "") {
				return nil
			}
			for _, level := range m.Efforts {
				if !e.allows(m.ID, level) && (m.ID == e.selection.Model || level != e.selection.StartExtra) {
					return nil
				}
			}
		}
		return list
	}
	if len(list) == 1 && customModelID(list[0].ID) {
		// Desktop does not publish a relative start tier for arbitrary
		// gateways. Only the exact, already active parent ID can be reused.
		m := list[0]
		if m.ID != e.selection.Model || !e.allows(m.ID, "") {
			return nil
		}
		for _, level := range m.Efforts {
			if !e.allows(m.ID, level) || slices.Index(effortLevels, level) > slices.Index(effortLevels, e.selection.Effort) {
				return nil
			}
		}
		return list
	}
	if len(list) == 0 || !fixedModel.MatchString(list[0].ID) {
		return nil
	}
	maxLevel := slices.Index(effortLevels, e.selection.Effort)
	if list[0].ID != e.selection.Model || maxLevel < 0 {
		return nil
	}
	for _, m := range list {
		if !permittedFirst(e.selection.Model, m.ID) || !e.allows(m.ID, "") {
			return nil
		}
		for _, level := range m.Efforts {
			if slices.Index(effortLevels, level) > maxLevel {
				return nil
			}
		}
	}
	return list
}

func (e *engine) creates(project string) bool {
	return e != nil && len(e.createTargets) > 0 && (project == "" || slices.Contains(e.createTargets, project))
}
func (e *engine) readyToCreate(project string) bool {
	return e.creates(project) && !e.exiting() && !e.preparingReview &&
		e.current.State != "running" && (e.ask == nil || !e.ask.open()) && !e.hasQuestion()
}
func (e *engine) targets(project string) bool {
	return e.readyToCreate(project) && (e.project == project || slices.Contains(e.selection.StartProjects, project))
}

func (b *bridge) startOffer(project string) []session.Model {
	if _, ok := b.project(project); !ok || !b.cfg.Create {
		return nil
	}
	if b.parents == nil {
		b.parents = make(map[string][]parentOffer)
	}
	var parents []parentOffer
	var choices []session.Model
	allLocal := true
	index := make(map[string]int)
	// The Desktop tool takes a fresh, explicit local cwd. Prefer this
	// project's offers and use other registered Desktop parents only when
	// their own Mod also listed the target. Never borrow CLI catalogs.
	order := make([]string, 0, len(b.order))
	for _, same := range []bool{true, false} {
		for _, id := range b.order {
			if !isCLI(id) && (b.index[id].Project == project) == same {
				order = append(order, id)
			}
		}
	}
	for _, id := range order {
		e := b.live(id)
		if !e.targets(project) || e.job != nil || len(e.startModels) == 0 {
			continue
		}
		if _, ok := b.project(e.project); !ok {
			continue
		}
		allLocal = allLocal && e.localCatalog
		p := e.parentOffer(id)
		for _, m := range e.startModels {
			i, seen := index[m.ID]
			if !seen {
				i = len(choices)
				index[m.ID] = i
				choices = append(choices, session.Model{ID: m.ID})
			}
			p.models = append(p.models, m)
			for _, level := range m.Efforts {
				if !slices.Contains(choices[i].Efforts, level) {
					choices[i].Efforts = append(choices[i].Efforts, level)
				}
			}
		}
		if len(p.models) > 0 {
			parents = append(parents, p)
		}
	}
	b.parents[project] = parents
	menu := modelCatalog(choices)
	if allLocal {
		menu = b.magpie.firstPicker(menu, parents)
	}
	return b.displayModels(menu, allLocal)
}

func (p parentOffer) backs(e *engine, project, model, effort string) bool {
	return e.targets(project) && e.project == p.project && e.startEpoch == p.epoch && e.selection.Model == p.model &&
		e.selection.Effort == p.effort && e.selection.FirstGate == p.firstGate &&
		offered(p.models, model, effort) && offered(e.startModels, model, effort)
}

func (e *engine) parentOffer(id string) parentOffer {
	return parentOffer{id: id, project: e.project, epoch: e.startEpoch, model: e.selection.Model,
		effort: e.selection.Effort, firstGate: e.selection.FirstGate}
}

func (b *bridge) startParent(q session.Start) string {
	return b.chooseParent(q).id
}

// Desktop puts the latest index reporter first, so list position is not
// evidence of a better parent. For an explicit pick, prefer verification
// before delivering text. Then favor the target's main workspace, an
// already matching selection and the configured entry. Break ties by ID.
func (b *bridge) chooseParent(q session.Start) parentOffer {
	var best parentOffer
	priority := -1
	consider := func(p parentOffer) {
		if q.Worktree != nil && !b.offersWorktree(b.live(p.id), q.Project) {
			return
		}
		if q.Permission != "" && !b.offersStartMode(b.live(p.id), q.Project, q.Permission) {
			return
		}
		rank := 0
		if q.Model != "" && p.firstGate {
			rank += 32
		}
		if p.project == q.Project {
			rank += 16
		}
		if !b.desktopCheckout(p.id) {
			rank += 8
		}
		if q.Model != "" && p.model == q.Model {
			rank += 4
		}
		if q.Effort != "" && p.effort == q.Effort {
			rank += 2
		}
		if p.id == b.cfg.Entry {
			rank++
		}
		if rank > priority || rank == priority && p.id < best.id {
			best, priority = p, rank
		}
	}
	if q.Model == "" {
		for _, id := range b.order {
			if !isCLI(id) {
				if e := b.live(id); e.readyToCreate(q.Project) && e.job == nil {
					consider(e.parentOffer(id))
				}
			}
		}
	} else {
		for _, p := range b.parents[q.Project] {
			if e := b.live(p.id); p.backs(e, q.Project, q.Model, q.Effort) && e.job == nil {
				consider(p)
			}
		}
	}
	return best
}

// session.list has a single picker for all the matching sessions. Never
// borrow a broader catalog from another project or a disconnected engine.
// The addressed engine and the Mod each revalidate the individual send.
func (b *bridge) commonModels(project string) []session.Model {
	out := []session.Model{}
	first, allLocal := true, true
	for _, id := range b.order {
		if isCLI(id) && (project == "" || b.created[id] == "") {
			continue
		}
		e := b.live(id)
		if e == nil || project != "" && e.project != project {
			continue
		}
		allLocal = allLocal && e.localCatalog
		if first {
			for _, m := range e.models {
				m.Efforts = slices.Clone(m.Efforts)
				out = append(out, m)
			}
			first = false
			continue
		}
		common := out[:0]
		for _, m := range out {
			if !e.allows(m.ID, "") {
				continue
			}
			m.Efforts = slices.DeleteFunc(m.Efforts, func(level string) bool { return !e.allows(m.ID, level) })
			common = append(common, m)
		}
		out = common
	}
	return b.displayModels(out, allLocal)
}
