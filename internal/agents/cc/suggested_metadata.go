package cc

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"
)

// Desktop's session-management tools do not report pending proposals.
// Read the one exact session ID only after a live Mod observed the tool.
// No CLI transcript, preference, credential or login file is a data source.
type desktopTaskRecord struct {
	SessionID, CLISessionID, CWD      string
	IsArchived, IsRemote              bool
	BackgroundTaskSuggestions         []json.RawMessage
	ResolvedBackgroundTaskSuggestions map[string]json.RawMessage
	SpawningTaskIDs                   []string
}
type desktopSuggestion struct {
	ID, Title, Tldr, Context, Target string
	Offer, Accepted, Edited          bool
	CreatedAt, ExpiresAt             int64
	digest                           string
}

func activeDesktopSuggestions(ctx context.Context, s taskSource) map[string]desktopSuggestion {
	if ctx.Err() != nil || !localID.MatchString(s.id) || !planHookUUID(s.sid) || s.root == "" {
		return nil
	}
	home, err := os.UserHomeDir()
	if err != nil || !filepath.IsAbs(home) {
		return nil
	}
	home, err = filepath.EvalSymlinks(home)
	if err != nil {
		return nil
	}
	var found string
	for _, name := range []string{"Claude-3p", "Claude"} {
		dir := filepath.Join(home, "Library", "Application Support", name, "claude-code-sessions")
		if _, err := os.Lstat(dir); os.IsNotExist(err) {
			continue
		}
		if hintIdentity(project{Path: dir}) == "" {
			return nil
		}
		// Only traverse the two Desktop namespace directories. Do not
		// list session files or guess a different session from a title.
		first, err := os.ReadDir(dir)
		if err != nil {
			return nil
		}
		for _, a := range first {
			if ctx.Err() != nil {
				return nil
			}
			if !a.IsDir() {
				continue
			}
			sub := filepath.Join(dir, a.Name())
			if hintIdentity(project{Path: sub}) == "" {
				return nil
			}
			second, err := os.ReadDir(sub)
			if err != nil {
				return nil
			}
			for _, z := range second {
				if !z.IsDir() {
					continue
				}
				path := filepath.Join(sub, z.Name(), s.id+".json")
				if _, err := os.Lstat(path); os.IsNotExist(err) {
					continue
				} else if err != nil || found != "" {
					return nil
				}
				found = path
			}
		}
	}
	if found == "" || ctx.Err() != nil {
		return nil
	}
	parent := project{Path: filepath.Dir(found)}
	identity := hintIdentity(parent)
	if identity == "" {
		return nil
	}
	d, err := os.OpenRoot(parent.Path)
	if err != nil {
		return nil
	}
	defer d.Close()
	dir, err := d.Stat(".")
	if err != nil || fileID(dir) != identity {
		return nil
	}
	f, err := openSource(d, filepath.Base(found))
	if err != nil {
		return nil
	}
	defer f.Close()
	st, err := f.Stat()
	if err != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0022 != 0 || !singleLink(st) || !pendingOwner(st) || st.Size() > 4<<20 {
		return nil
	}
	var record desktopTaskRecord
	dec := json.NewDecoder(io.LimitReader(f, 4<<20))
	if dec.Decode(&record) != nil || dec.Decode(new(any)) != io.EOF || record.SessionID != s.id || record.CLISessionID != s.sid ||
		record.IsArchived || record.IsRemote || discoveryPath(record.CWD) != s.root {
		return nil
	}
	current, err := os.Lstat(found)
	if err != nil || !sameSource(st, current) || hintIdentity(parent) != identity || ctx.Err() != nil {
		return nil
	}
	pending := map[string]desktopSuggestion{}
	seen := map[string]bool{}
	for _, id := range record.SpawningTaskIDs {
		seen[id] = true
	}
	for id := range record.ResolvedBackgroundTaskSuggestions {
		seen[id] = true
	}
	now := time.Now().UnixMilli()
	for _, raw := range record.BackgroundTaskSuggestions {
		var item desktopSuggestion
		if json.Unmarshal(raw, &item) != nil || !proposedTaskID.MatchString(item.ID) {
			continue
		}
		if seen[item.ID] {
			delete(pending, item.ID)
			continue
		}
		seen[item.ID] = true
		if item.Context != "fresh" || item.Target != "" && item.Target != "local" || item.Offer || item.Accepted || item.Edited ||
			item.CreatedAt <= 0 || item.CreatedAt > now || item.ExpiresAt <= now || item.Tldr == "" || strings.TrimSpace(item.Tldr) != item.Tldr {
			continue
		}
		var fields map[string]json.RawMessage
		if json.Unmarshal(raw, &fields) != nil {
			continue
		}
		eligible := true
		for _, k := range []string{"cwd", "cloudEnvironmentId", "cloudPoolId", "cloudRepository", "autoStart", "acceptedPicks"} {
			if _, ok := fields[k]; ok {
				eligible = false
			}
		}
		if !eligible {
			continue
		}
		hash := sha256.Sum256(raw)
		item.digest = hex.EncodeToString(hash[:])
		pending[item.ID] = item
	}
	return pending
}
