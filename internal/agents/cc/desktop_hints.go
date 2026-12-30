package cc

// A desktop row is only a hint for the user's explicit open action. A
// dormant row grants no access to history, tools, creation, or approvals.
// Only a newly bound, live native Mod can provide those operations.
import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"

	"tapit/protocol/session"
)

const desktopHintsFile = "desktop-open.json"
const maxHintBytes = maxBridgeBody

type desktopHint struct {
	ID               string `json:"id"`
	Project          string `json:"project"`
	Identity         string `json:"directory"`
	AwaitingCheckout bool   `json:"awaiting_checkout,omitempty"`
}
type desktopHints struct {
	Registration string        `json:"registration"`
	Rows         []desktopHint `json:"rows"`
}

func hintIdentity(p project) string {
	if p.Path == "" {
		return ""
	}
	real, err := existingDir(p.Path)
	if err != nil || real != p.Path {
		return ""
	}
	st, err := os.Lstat(real)
	if err != nil || !st.IsDir() {
		return ""
	}
	return fileID(st)
}
func (b *bridge) hintProjects() map[string]string {
	projects := map[string]string{}
	for _, p := range b.discovered.projects(b.cfg) {
		owner := p
		if b.cfg.UserPlugin {
			owner, _ = b.cfg.owner()
		}
		if !owner.Installed || !owner.Registered {
			continue
		}
		if identity := hintIdentity(p); identity != "" {
			projects[p.ID] = identity
		}
	}
	return projects
}
func safeHint(st os.FileInfo) bool {
	return st.Mode() == 0600 && st.Size() <= maxHintBytes && pendingOwner(st) && singleLink(st)
}

func (b *bridge) restoreDesktopHints() {
	projects := b.hintProjects()
	if len(projects) == 0 {
		return
	}
	_ = withPendingDir(filepath.Dir(b.cfg.Socket), func(root *os.Root, _ *os.File) error {
		if !b.pendingEnabled(root) {
			return errInactive
		}
		f, err := openSource(root, desktopHintsFile)
		if err != nil {
			return err
		}
		defer f.Close()
		st, err := f.Stat()
		if err != nil || !safeHint(st) {
			return errInactive
		}
		data, err := io.ReadAll(io.LimitReader(f, maxHintBytes+1))
		var hints desktopHints
		if err != nil || len(data) > maxHintBytes || json.Unmarshal(data, &hints) != nil || hints.Registration != filepath.Base(b.cfg.Socket) || len(hints.Rows) > maxDesktopRows {
			return errInactive
		}
		b.lastHints = data
		seen := map[string]bool{}
		for _, v := range hints.Rows {
			if !localID.MatchString(v.ID) || seen[v.ID] || v.Identity == "" || v.Identity != projects[v.Project] {
				continue
			}
			seen[v.ID] = true
			if _, exists := b.index[v.ID]; exists {
				continue
			}
			b.insert(session.Info{Project: v.Project, ID: v.ID})
			b.dormant[v.ID] = v.Identity
			if v.AwaitingCheckout && discoveryEnabled(b.cfg) {
				if b.discovered.checkouts == nil {
					b.discovered.checkouts = make(map[string]desktopCheckoutBinding)
				}
				b.discovered.checkouts[v.ID] = desktopCheckoutBinding{project: v.Project, awaiting: true}
			}
		}
		return nil
	})
}

// Only a successful full Desktop refresh can replace the hints. Do not
// persist titles, messages, native login data, CLI IDs or permission state.
func (b *bridge) storeDesktopHints(rows []session.Info) {
	projects := b.hintProjects()
	if len(projects) == 0 {
		return
	}
	data := desktopHints{Registration: filepath.Base(b.cfg.Socket)}
	seen := map[string]bool{}
	b.mu.Lock()
	for _, v := range rows {
		identity := projects[v.Project]
		if !localID.MatchString(v.ID) || seen[v.ID] || identity == "" || b.index[v.ID].Project != v.Project || b.groupedChat(v.ID) {
			continue
		}
		seen[v.ID] = true
		data.Rows = append(data.Rows, desktopHint{
			ID: v.ID, Project: v.Project, Identity: identity,
			AwaitingCheckout: b.discovered.checkouts[v.ID].awaiting,
		})
	}
	prev, stopped := b.lastHints, b.stopped
	b.mu.Unlock()
	if stopped || len(data.Rows) > maxDesktopRows {
		return
	}
	raw, err := json.Marshal(data)
	if err != nil || len(raw) > maxHintBytes || bytes.Equal(raw, prev) {
		return
	}
	err = withPendingDir(filepath.Dir(b.cfg.Socket), func(root *os.Root, _ *os.File) error {
		if !b.pendingEnabled(root) {
			return errInactive
		}
		if st, e := root.Lstat(desktopHintsFile); e == nil {
			if !safeHint(st) {
				return errInactive
			}
		} else if !os.IsNotExist(e) {
			return e
		}
		tmp := desktopHintsFile + ".new"
		if err := removeHintFile(root, tmp); err != nil {
			return err
		}
		f, e := root.OpenFile(tmp, os.O_CREATE|os.O_EXCL|os.O_WRONLY, 0600)
		if e != nil {
			return e
		}
		defer root.Remove(tmp)
		_, e = f.Write(raw)
		if e = errors.Join(e, f.Close()); e != nil {
			return e
		}
		return root.Rename(tmp, desktopHintsFile)
	})
	if err == nil {
		b.mu.Lock()
		b.lastHints = raw
		b.mu.Unlock()
	}
}
func removeHintFile(root *os.Root, name string) error {
	st, err := root.Lstat(name)
	if os.IsNotExist(err) {
		return nil
	}
	if err != nil || !safeHint(st) {
		return errInactive
	}
	return root.Remove(name)
}

func (b *bridge) hintAllowed(id, projectID string) bool {
	identity := b.dormant[id]
	if identity == "" {
		return true
	}
	p, ok := b.project(projectID)
	return ok && identity == hintIdentity(p)
}
