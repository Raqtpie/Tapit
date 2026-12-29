package main

// An opt-in loopback fixture for testing the *production* app. It has no access
// to installed agents. No fake data or fallback identity is linked into the app.
import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"tapit/internal/daemon"
	"testing"
	"time"

	"github.com/google/uuid"
	"github.com/skip2/go-qrcode"
	"tapit/internal/pairing"
	"tapit/internal/security"
	"tapit/internal/transport/relay"
	"tapit/protocol"
	"tapit/protocol/approval"
	"tapit/protocol/device"
	"tapit/protocol/message"
	"tapit/protocol/session"
)

type mockThread struct {
	agent, id, project, title, state, turn string
	entries                                []session.Entry
	request                                *approval.Request
	stream                                 string
}

func (m *mockThread) begin(text, model, effort string) {
	m.turn = uuid.NewString()
	if text != "" {
		m.entries = append(m.entries, session.Entry{Role: "user", Text: text, Step: len(m.entries) + 1})
	}
	m.request = nil
	m.state = "running"
	m.stream = "收到。正在核对这个会话的项目、轮次与审批记录。先确认当前设备已连接，再逐步同步历史记录。同步时会保留手机草稿，避免重复提交。"
	m.entries = append(m.entries, session.Entry{Role: "assistant", Step: len(m.entries) + 1, Text: "正在同步…", Model: model, Effort: effort})
}

type demo map[string]*mockThread

func fixtures() demo {
	out := demo{}
	for i, x := range [][6]string{
		{"codex", "codex:alpha", "atlas", "并发重放与限流压测", "检查并发请求的边界。", "我已整理 **并发测试** 的关键步骤。重点核对重复请求的处理，确保一次操作只产生一条记录。"},
		{"codex", "codex:note", "lab", "整理变更摘要", "给我一份简短摘要。", "已归纳三处变更。请在电脑核对首次配对的权限范围。"},
		{"cc", "local_beta", "atlas", "检查项目构建记录", "帮我整理本次构建结果。", "准备创建报告，请确认下面的文件名和正文。"},
		{"agy", "gamma", "orbit", "Tapit 移动端 UI 设计稿同步", "把主导航压缩到三个入口。", "保留主页、会话和设备。进入会话后，可在输入框旁选择下一轮模型。"},
	} {
		m := &mockThread{agent: x[0], id: x[1], project: x[2], title: x[3], turn: uuid.NewString(), state: "completed"}
		m.entries = []session.Entry{{Role: "user", Step: 1, Text: x[4]}, {Role: "assistant", Step: 2, Text: x[5]}}
		if i == 0 || i == 3 {
			m.state = "running"
		}
		if i == 2 {
			details := approval.Details{Operation: "create", Target: "report.md", TargetKind: "file", Negative: "decline", Content: "# 构建记录\n\n所有示例均为合成数据，不会在电脑写文件。"}
			m.request = &approval.Request{Ref: approval.Ref{ApprovalID: "approval", SessionID: m.id, InstanceID: uuid.NewString(), TurnID: m.turn, CallID: "create"}, Details: &details, ExpiresAtMS: time.Now().Add(12 * time.Minute).UnixMilli()}
		}
		out[m.id] = m
	}
	return out
}
func (d demo) reply(body protocol.Payload) protocol.Payload {
	denied := session.Result{Code: "not_available"}
	ok := session.Result{Code: "submitted", Accepted: true}
	switch v := body.(type) {
	case *device.Hello:
		agents := []device.Agent{}
		for _, name := range []string{"codex", "cc", "agy"} {
			caps := []string{"session.title", "approval.details", "agent.route", "session.stop.preview", "session.timing", "session.activity", "session.start", "session.read", "session.history", "session.list", "session.stop", "session.continue", "approval.decision", "message.send", "message.model", "message.effort"}
			if name == "codex" {
				caps = append(caps, "session.stop.all")
			}
			agents = append(agents, device.Agent{Name: name, Available: true, Capabilities: caps})
		}
		return device.Snapshot{Agents: agents}
	case *session.List:
		s := session.Snapshot{Agent: v.Agent, Sessions: []session.Info{}}
		levels := []string{"low", "medium", "high"}
		s.Projects = []session.Project{{ID: "atlas", Name: "Atlas", CanCreate: true}}
		switch v.Agent {
		case "cc":
			s.Models = []session.Model{{ID: "sonnet", Name: "Sonnet", Efforts: levels}, {ID: "opus", Name: "Opus", Efforts: levels}}
		case "agy":
			s.Projects = []session.Project{{ID: "orbit", Name: "Orbit", CanCreate: true}}
			s.Models = []session.Model{{ID: "gemini-helium", Name: "Gemini Helium", Efforts: append(levels, "xhigh")}}
		case "codex":
			s.Projects = append(s.Projects, session.Project{ID: "lab", Name: "Tapit", CanCreate: false}, session.Project{ID: "empty", Name: "Playground", CanCreate: true})
			s.Models = []session.Model{{ID: "sample", Name: "Astra", Efforts: append(levels, "xhigh")}, {ID: "mini", Name: "Mini", Efforts: levels}}
		}
		s.Projects = append([]session.Project{{ID: session.GeneralProject, Name: "普通对话", CanCreate: true}}, s.Projects...)
		for _, m := range d {
			if m.agent != v.Agent {
				continue
			}
			a := session.Activity(m.state)
			if a == "completed" {
				a = "idle"
			}
			if m.request != nil {
				a = "pending"
			}
			s.Sessions = append(s.Sessions, session.Info{ID: m.id, Title: m.title, Steps: len(m.entries), Project: m.project, Activity: a})
		}
		s.PrepareActivity(*v, time.Now().UnixMilli())
		return s
	case *session.History:
		m := d[v.SessionID]
		if m == nil {
			return denied
		}
		page := session.Page{SessionID: m.id, Entries: append([]session.Entry(nil), m.entries...)}
		page.PrepareTiming(v.IncludeTiming)
		return page
	case *session.Read:
		m := d[v.SessionID]
		if m == nil {
			return denied
		}
		if m.request != nil {
			return *m.request
		}
		var chunk string
		if len(m.stream) > 0 {
			chars := []rune(m.stream)
			text := chars[:min(3, len(chars))]
			chunk = string(text)
			m.stream = string(chars[len(text):])
			m.entries[len(m.entries)-1].Text += chunk
			if m.stream == "" {
				m.state = "completed"
			}
		}
		text := m.entries[len(m.entries)-1].Text
		cursor := v.Offset
		reset := v.TurnID != m.turn || cursor > len([]rune(text))
		if reset {
			cursor = 0
		}
		return message.Delta{SessionID: m.id, TurnID: m.turn, Step: len(m.entries), Offset: len([]rune(text)), State: m.state, Final: m.state != "running", Reset: reset, Text: string([]rune(text)[cursor:])}
	case *message.Send:
		m := d[v.SessionID]
		if m == nil || m.state == "running" {
			return denied
		}
		m.begin(v.Text, v.Model, v.Effort)
		return ok
	case *session.Start:
		if !v.Valid() || v.Agent == "cc" && (v.Model != "" || v.Effort != "") {
			return denied
		}
		catalog := d.reply(&session.List{Agent: v.Agent}).(session.Snapshot)
		allowed := false
		for _, p := range catalog.Projects {
			if p.ID == v.Project && p.CanCreate {
				allowed = true
				break
			}
		}
		if !allowed || (v.Agent != "codex" && v.Agent != "agy" && v.Agent != "cc") {
			return denied
		}
		m := &mockThread{agent: v.Agent, id: uuid.NewString(), project: v.Project, title: session.FirstTitle(v.Text)}
		if os.Getenv("TAPIT_LAB_REDACT_TITLES") == "1" {
			switch v.Agent {
			case "codex":
				m.title = "Codex · " + m.id[len(m.id)-6:]
			case "cc":
				m.title = "Claude Code · " + m.id[len(m.id)-6:]
			case "agy":
				m.title = "Tapit 新会话"
			}
		}
		m.begin(v.Text, v.Model, v.Effort)
		d[m.id] = m
		return session.Snapshot{Agent: v.Agent, Sessions: []session.Info{{ID: m.id, Project: m.project, Title: m.title, Created: true}}}
	case *session.PreviewStop:
		m := d[v.SessionID]
		if m == nil || m.state != "running" || m.request != nil {
			return denied
		}
		return session.StopTarget{Target: session.Target{SessionID: m.id, TurnID: m.turn}}
	case *session.Stop:
		m := d[v.SessionID]
		if v.FromList && (m == nil || m.state != "running" || m.request != nil || m.turn != v.TurnID) {
			return session.Result{Code: "stop_unavailable"}
		}
		if m == nil || m.turn != v.TurnID || v.All && m.agent != "codex" {
			return denied
		}
		m.state = "cancelled"
		m.stream = ""
		return ok
	case *session.Continue:
		m := d[v.SessionID]
		if m == nil || m.turn != v.TurnID || m.state != "cancelled" {
			return denied
		}
		m.begin("", "", "")
		return ok
	case *approval.Decision:
		m := d[v.SessionID]
		if m == nil || m.request == nil || m.request.Ref != v.Ref {
			return denied
		}
		m.request = nil
		m.entries = append(m.entries, session.Entry{Role: "assistant", Step: len(m.entries) + 1, Text: "已收到本次决定。测试不会写入文件。"})
		m.turn = uuid.NewString()
		return ok
	}
	return denied
}

func TestMobileCreationScope(t *testing.T) {
	d := fixtures()
	before := len(d)
	for _, q := range []session.Start{
		{Agent: "codex", Project: "lab", Text: "read only"},
		{Agent: "codex", Project: "orbit", Text: "different agent"},
		{Agent: "cc", Project: "", Text: "missing grant"},
		{Agent: "agy", Project: session.GeneralProject, Text: "  "},
	} {
		if got, ok := d.reply(&q).(session.Result); !ok || got.Accepted || len(d) != before {
			t.Fatal("unexpected session")
		}
	}
	const text = "Build a new mobile session in this project"
	for _, agent := range []string{"agy", "cc", "codex"} {
		q := session.Start{Agent: agent, Project: session.GeneralProject, Text: text}
		for _, flag := range []string{"0", "1"} {
			t.Setenv("TAPIT_LAB_REDACT_TITLES", flag)
			got := d.reply(&q).(session.Snapshot)
			if len(got.Sessions) != 1 {
				t.Fatal("missing new session")
			}
			s := got.Sessions[0]
			if !s.Created || s.Project != session.GeneralProject || s.Title == "" || (s.Title == session.FirstTitle(text)) != (flag == "0") || d[s.ID].title != s.Title {
				t.Fatal("unexpected creation title or project")
			}
		}
	}
}

func TestAndroidLab(t *testing.T) {
	dir := os.Getenv("TAPIT_LAB_DIR")
	if dir == "" {
		t.Skip("explicit private test directory required")
	}
	if !filepath.IsAbs(dir) {
		t.Fatal("lab directory must be absolute")
	}
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	addr, db := local(t)
	host, err := security.Identity(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	offer, err := pairing.New(host, addr, 5*time.Minute)
	if err != nil {
		t.Fatal(err)
	}
	img := filepath.Join(dir, "invite.png")
	if err = qrcode.WriteFile(offer.URI(), qrcode.Medium, 768, img); err != nil {
		t.Fatal(err)
	}
	defer os.Remove(img)
	fmt.Println("test relay", addr)
	ctx, cancel := context.WithTimeout(t.Context(), 20*time.Minute)
	defer cancel()
	go func() {
		for ctx.Err() == nil {
			if _, err := os.Stat(filepath.Join(dir, "stop")); err == nil {
				cancel()
				return
			}
			time.Sleep(300 * time.Millisecond)
		}
	}()
	if _, err = offer.Run(ctx, host, db); err != nil {
		t.Fatal(err)
	}
	os.Remove(img)
	links, err := db.ActiveLinks(ctx)
	if err != nil || len(links) != 1 {
		t.Fatal("registration failed")
	}
	registry := labAgents()
	if os.Getenv("TAPIT_LAB_SESSION_TOOLS") == "1" {
		registry = sessionToolsLab()
		if os.Getenv("TAPIT_LAB_VISUAL") == "1" {
			registry = visualLab(t)
		}
	}
	daemon.Manage(ctx, db, host, relay.Client{}, registry)
}
