package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/google/uuid"

	"tapit/internal/agents"
	"tapit/protocol"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

// Set TAPIT_LAB_SESSION_TOOLS=1 with TestAndroidLab. Each simulated host has
// its own in-memory conversations. Only the paired phone drives the fixture.
type toolsLabAdapter struct {
	labAdapter
	project, root string
	visual        string
	panels        map[string][]session.PanelItem
	related       map[string]bool // links are absent from the root list, value grants input
}

func newToolsLab(name, project, id, title, prompt, answer string) *toolsLabAdapter {
	a := &toolsLabAdapter{
		labAdapter: labAdapter{Scaffold: agents.Scaffold{ID: name}, data: demo{}},
		project:    project, root: id, panels: map[string][]session.PanelItem{}, related: map[string]bool{},
	}
	a.thread(id, title, prompt, answer)
	return a
}

func (a *toolsLabAdapter) thread(id, title, prompt, answer string) {
	a.data[id] = &mockThread{agent: a.ID, id: id, project: a.project, title: title, turn: uuid.NewString(), state: "completed",
		entries: []session.Entry{{Role: "user", Step: 1, Text: prompt}, {Role: "assistant", Step: 2, Text: answer}}}
}

func (a *toolsLabAdapter) link(kind, status, title, answer string, send bool) {
	id := uuid.NewString()
	prompt := title
	if !strings.HasSuffix(prompt, "？") {
		prompt = "请说说「" + title + "」的进展。"
	}
	a.thread(id, title, prompt, answer)
	a.related[id] = send
	a.panels[a.root] = append(a.panels[a.root], session.PanelItem{
		Kind: kind, ID: uuid.NewString(), Title: title, Status: status, SessionID: id, Project: a.project, CanOpen: true, CanSend: send,
	})
	a.panels[id] = []session.PanelItem{{Kind: "parent", ID: "origin", Title: a.data[a.root].title,
		SessionID: a.root, Project: a.project, CanOpen: true, CanSend: true}}
}

func sessionToolsLab() agents.Registry {
	codex := newToolsLab("codex", "atlas", "codex:atlas", "移动端会话面板与快速输入",
		"帮我梳理本次移动端改动，尤其是键盘和会话切换。",
		"键盘弹出后，命令菜单仍留在输入框上方。切换到侧聊再返回，原会话的草稿也会保留。\n\n还差两项检查：小屏横屏和多设备同时操作。")
	codex.panels[codex.root] = []session.PanelItem{
		{Kind: "goal", ID: "goal", Title: "让手机端会话切换更顺手", Status: "active"},
		{Kind: "task", ID: "smoke", Title: "验证小屏横屏和跨设备草稿", Status: "pending"},
		{Kind: "artifact", ID: "report", Title: "移动端回归清单.md", Detail: "键盘、草稿和会话切换，共 18 项。"},
		{Kind: "branch", ID: "branch", Title: "feat/mobile-panel", Status: "current"},
		{Kind: "skill", ID: "skill", Title: "mobile-check", Detail: "检查移动端布局与可访问性。"},
		{Kind: "source", ID: "source", Title: "界面设计说明", URL: "https://docs.example.invalid/atlas/mobile"},
	}
	for i, change := range []struct{ branch, title, state, checkout string }{
		{"feat/mobile-panel", "会话面板分组与搜索", "open", "current"},
		{"fix/keyboard", "键盘展开时保留命令菜单", "merged", "idle"},
		{"feat/draft-sync", "切换会话时保留草稿", "draft", "idle"},
	} {
		id := fmt.Sprint(142 - i)
		codex.panels[codex.root] = append(codex.panels[codex.root],
			session.PanelItem{Kind: "pr", ID: id, Title: "#" + id + " " + change.title, Branch: change.branch, Status: change.state, URL: "https://git.example.invalid/tapit/atlas/pull/" + id},
			session.PanelItem{Kind: "worktree", ID: "tree-" + id, Title: "Atlas · " + change.title, Branch: change.branch, Status: change.checkout})
	}
	for _, topic := range []string{"键盘避让", "草稿隔离", "面板搜索", "历史分页", "断线恢复", "分支选择", "横屏布局", "大字号", "设备切换"} {
		codex.link("side", "idle", topic, "已将"+topic+"加入回归清单，可以继续补充测试用例。", true)
	}
	codex.link("child", "completed", "小屏回归", "已检查 320 和 390 两档宽度。横屏时还要复核键盘占用的高度。", true)
	codex.link("agent", "completed", "无障碍检查", "读屏可以区分同名按钮，已检查焦点顺序。", false)
	codex.panels[codex.root] = append(codex.panels[codex.root],
		session.PanelItem{Kind: "agent", ID: "rtl", Title: "双向布局检查", Status: "running", Detail: "正在检查返回按钮的方向。"},
		session.PanelItem{Kind: "agent", ID: "tablet", Title: "平板分屏检查", Status: "blocked", Detail: "等待分屏截图。"})

	cc := newToolsLab("cc", "atlas", "local_atlas", "发布前构建检查",
		"发布前还需要核对哪些内容？", "构建已通过。子会话分别整理了变更日志和回归范围，合并前还需复核版本号。")
	cc.link("side", "attached", "打包格式", "可以在这个侧聊里继续提问。", true)
	cc.link("child", "attached", "变更日志", "已把本次修复按键盘、会话和工作树分成三组。", true)
	cc.link("child", "detached", "回归范围", "已选出 12 个关键用例，建议先检查新建会话。", true)
	cc.panels[cc.root] = append(cc.panels[cc.root],
		session.PanelItem{Kind: "agent", ID: "build", Title: "构建日志核对", Status: "completed", Detail: "未发现新的构建警告。"},
		session.PanelItem{Kind: "task", ID: "version", Title: "复核版本号", Status: "pending"})

	agy := newToolsLab("agy", "orbit", "orbit-ui", "导航与界面走查",
		"检查一下导航设计。", "已将导航收敛为主页、会话、设备三个入口。窄屏方案已拆到单独的分支会话。")
	agy.link("side", "completed", "为什么选择底部导航？", "三个高频入口都能单手触及。", false)
	agy.link("fork", "idle", "窄屏导航方案", "窄屏下保留图标和短标签。", true)
	agy.panels[agy.root] = append(agy.panels[agy.root],
		session.PanelItem{Kind: "artifact", ID: "audit", Title: "导航走查报告", Detail: "共 6 项建议，已采纳 4 项。"},
		session.PanelItem{Kind: "environment", ID: "local", Title: "Orbit 本地环境", Status: "current"},
		session.PanelItem{Kind: "agent", ID: "contrast", Title: "对比度检查", Status: "completed", Detail: "正文色彩对比度通过。"})
	return agents.Registry{codex, cc, agy}
}

// Serve one synthetic fixture through the normal authenticated file stream.
// The rendered marker is after the padding so a truncated document is visible.
func visualLab(t *testing.T) agents.Registry {
	registry := sessionToolsLab()
	a := registry[0].(*toolsLabAdapter)
	dir, err := filepath.EvalSymlinks(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	dir = filepath.Join(dir, "visualizations")
	if err = os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	a.visual = filepath.Join(dir, "preview.html")
	const prefix = "<!--"
	const suffix = `--><main style="padding:24px;border-radius:15px;background:#e1f2e9;color:#13372f"><h2>4 MiB · 离线预览</h2><p id="check">验证中…</p><button id="advance">点按测试</button></main><script>
const statusLine=document.getElementById("check");
if(self.origin==="null") statusLine.textContent="文档完整 · 交互已就绪";
document.getElementById("advance").onclick=()=>statusLine.textContent="按钮响应正常 ✓";
</script>`
	const size = 4 << 20
	// Representative escaped srcdoc expansion, with non-ASCII text at EOF.
	padding := strings.Repeat("A&B  ", size/5+1)[:size-len(prefix)-len(suffix)]
	if err = os.WriteFile(a.visual, []byte(prefix+padding+suffix), 0600); err != nil {
		t.Fatal(err)
	}
	a.thread("codex:visual", "离线可视化边界测试", "检查大文件的渲染和按钮。", fmt.Sprintf("::codex-inline-vis{file=%q title=\"本地图表\"}", a.visual))
	return registry
}
func (a *toolsLabAdapter) MayReadFile(_ context.Context, sid, path string) bool {
	return a.visual != "" && a.ID == "codex" && sid == "codex:visual" && path == a.visual
}

func (a *toolsLabAdapter) Open(context.Context) (agents.Runtime, error) { return a, nil }

func (a *toolsLabAdapter) Capabilities() []string {
	caps := []string{"session.list", "session.history", "session.read", "message.send", "session.start",
		"session.panel", "session.worktree", "session.commands"}
	if a.ID == "codex" || a.ID == "cc" {
		caps = append(caps, "session.prompt-suggestion")
	}
	if a.ID == "codex" {
		caps = append(caps, "session.commands.side")
	}
	return caps
}

// Only the synthetic root has an existing hint. Related chats and the
// large-file fixture deliberately have no suggestion, even on capable hosts.
func (a *toolsLabAdapter) Read(ctx context.Context, q session.Read) (protocol.Payload, error) {
	payload, err := a.labAdapter.Read(ctx, q)
	if d, ok := payload.(message.Delta); ok && q.IncludePromptSuggestion && q.SessionID == a.root && d.CanSuggest() {
		switch a.ID {
		case "codex":
			d.PromptSuggestion = "把剩下两项整理成测试步骤"
		case "cc":
			d.PromptSuggestion = "列出发布前需要核对的版本号"
		}
		return d, err
	}
	return payload, err
}

func (a *toolsLabAdapter) List(ctx context.Context, q session.List) (session.Snapshot, error) {
	if !q.Valid() || q.Agent != a.ID {
		return session.Snapshot{}, errLab
	}
	s, err := a.labAdapter.List(ctx, q)
	if err != nil {
		return s, err
	}
	s.Projects = slices.DeleteFunc(s.Projects, func(p session.Project) bool { return p.ID != a.project && p.ID != session.GeneralProject })
	s.Sessions = slices.DeleteFunc(s.Sessions, func(v session.Info) bool {
		_, hidden := a.related[v.ID]
		return hidden || q.Project != "" && v.Project != q.Project
	})
	slices.SortFunc(s.Sessions, func(x, y session.Info) int { return strings.Compare(x.ID, y.ID) })
	s.Sessions = s.Sessions[min(q.Offset, len(s.Sessions)):]
	s.PrepareActivity(q, time.Now().UnixMilli())
	return s, nil
}

func (a *toolsLabAdapter) Panel(_ context.Context, q session.PanelRead) (session.Panel, error) {
	m := a.data[q.SessionID]
	if m == nil || m.project != q.Project {
		return session.Panel{}, errLab
	}
	return session.Panel{SessionID: m.id, Project: m.project, Items: append([]session.PanelItem{}, a.panels[m.id]...)}, nil
}

func (a *toolsLabAdapter) writable(id string) bool {
	send, related := a.related[id]
	m := a.data[id]
	return m != nil && m.state == "completed" && (!related || send)
}

func (a *toolsLabAdapter) Send(_ context.Context, q message.Send) error {
	if !q.Valid() || !a.writable(q.SessionID) {
		return agents.ErrPromptNotSubmitted
	}
	m := a.data[q.SessionID]
	m.begin(q.Text, q.Model, q.Effort)
	m.stream = "已在「" + m.title + "」收到这条消息。"
	return nil
}

func (a *toolsLabAdapter) Commands(_ context.Context, q session.CommandsRead) (session.Commands, error) {
	m := a.data[q.SessionID]
	if !a.writable(q.SessionID) || m.project != q.Project {
		return session.Commands{}, errLab
	}
	menu := session.Commands{SessionID: m.id, Project: m.project}
	switch a.ID {
	case "codex":
		menu.Items = []session.Command{
			{Name: "compact", Source: "builtin", Description: "压缩当前会话的上下文"},
			{Name: "review", Source: "builtin", Args: true, Description: "审查未提交的改动，可指定检查重点"},
			{Name: "mobile-check", Source: "skill", Args: true, Description: "检查移动端布局与可访问性"},
		}
		if q.IncludeSideChat && q.SessionID == a.root {
			menu.Items = append(menu.Items, session.Command{Name: "btw", Source: "builtin", Args: true, Description: "在独立侧边会话中提问，保留主会话上下文"})
		}
	case "cc":
		menu.Items = []session.Command{
			{Name: "context", Source: "builtin", Description: "查看当前上下文用量"},
			{Name: "compact", Source: "builtin", Args: true, Description: "压缩上下文，可指定保留内容"},
			{Name: "release:check", Source: "plugin", Args: true, Description: "核对发布清单"},
		}
	case "agy":
		menu.Items = []session.Command{
			{Name: "layout-audit", Source: "skill", Description: "检查导航布局"},
			{Name: "draft", Source: "skill", Args: true, Description: "起草走查报告"},
		}
	}
	for i := range menu.Items {
		menu.Items[i].ID = fmt.Sprintf("%s.%d", m.turn, i)
	}
	return menu, nil
}

func (a *toolsLabAdapter) RunCommand(ctx context.Context, q session.RunCommand) (session.CommandResult, error) {
	if !q.Valid() {
		return session.CommandResult{}, errLab
	}
	menu, err := a.Commands(ctx, session.CommandsRead{SessionID: q.SessionID, Project: q.Project, IncludeSideChat: q.SideChat})
	if err != nil {
		return session.CommandResult{}, err
	}
	for _, cmd := range menu.Items {
		if cmd.ID != q.ID || !cmd.Args && q.Args != "" {
			continue
		}
		res := session.CommandResult{SessionID: q.SessionID, Project: q.Project, ID: q.ID}
		if cmd.Name == "btw" {
			a.link("side", "idle", q.Args, "已在独立侧聊收到问题。", true)
			res.SideSessionID = a.panels[a.root][len(a.panels[a.root])-1].SessionID
		} else if cmd.Name == "context" {
			res.Text = "当前上下文已使用 12,800 / 200,000 个 token。"
		} else {
			res.Started = true
			m := a.data[q.SessionID]
			m.begin("", "", "")
			m.stream = "已完成 /" + cmd.Name + "。"
			if q.Args != "" {
				m.stream += "本次参数为「" + q.Args + "」。"
			}
		}
		return res, nil
	}
	return session.CommandResult{}, errLab
}

func (a *toolsLabAdapter) Workspace(_ context.Context, q session.WorkspaceRead) (session.Workspace, error) {
	if q.Agent != a.ID || q.Project != a.project {
		return session.Workspace{}, errLab
	}
	return session.Workspace{Agent: a.ID, Project: a.project, Current: "main", Branches: []session.Branch{
		{Name: "main", Revision: strings.Repeat("a1", 20)},
		{Name: "release/mobile", Revision: strings.Repeat("b2", 20)},
		{Name: "feat/session-panel", Revision: strings.Repeat("c3", 20)},
	}}, nil
}

func (a *toolsLabAdapter) Start(ctx context.Context, q session.Start) (session.Info, error) {
	if q.Agent != a.ID || q.Project != a.project && q.Project != session.GeneralProject {
		return session.Info{}, agents.ErrStartNotDispatched
	}
	if w := q.Worktree; w != nil {
		ws, err := a.Workspace(ctx, session.WorkspaceRead{Agent: q.Agent, Project: q.Project})
		if err != nil || !slices.Contains(ws.Branches, session.Branch{Name: w.Base, Revision: w.Revision}) {
			return session.Info{}, agents.ErrStartNotDispatched
		}
	}
	info, err := a.labAdapter.Start(ctx, q)
	if w := q.Worktree; err == nil && w != nil {
		a.data[info.ID].stream = "本次会话使用从 " + w.Base + " 创建的独立工作树。"
		a.panels[info.ID] = []session.PanelItem{{Kind: "worktree", ID: "checkout", Title: "独立工作树", Status: "current", Branch: w.Base, Detail: "基准提交 " + w.Revision[:8]}}
	}
	return info, err
}
