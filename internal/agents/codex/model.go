package codex

import (
	"context"

	"tapit/protocol/model"
)

func (c *client) ModelSettings(ctx context.Context, q model.Read) (model.Snapshot, error) {
	id := nativeID(q.SessionID)
	if !q.Valid() || id == "" {
		return model.Snapshot{}, errUnavailable
	}
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return model.Snapshot{}, err
	}
	defer unlock()
	v, err := c.readSettings(ctx, id, false)
	if err == nil {
		if v.provider == "" {
			v.model.Fast = nil
		} else {
			rows, _ := c.providerCatalog(ctx, v.provider)
			v.model = catalogSnapshot(v.model, rows)
		}
	}
	return v.model, err
}

// Omitting effort or sending null preserves the previous thread's effort in
// App Server. Resolve "default" from the selected model's live catalog entry.
func resolveSelection(rows []nativeModel, q model.Set) (selection, error) {
	var selected selection
	for _, m := range rows {
		if m.Hidden || m.Model != q.Model {
			continue
		}
		if selected.model != "" {
			return selection{}, errUnavailable
		}
		if len(m.SupportedReasoningEfforts) == 0 && q.Effort == "" {
			selected = selection{model: m.Model}
			continue
		}
		effort := q.Effort
		if effort == "" {
			effort = m.DefaultReasoningEffort
		}
		if effort == "" {
			return selection{}, errUnavailable
		}
		for _, option := range m.SupportedReasoningEfforts {
			if option.ReasoningEffort == effort {
				selected = selection{m.Model, effort}
				break
			}
		}
		if selected.model == "" {
			return selection{}, errUnavailable
		}
	}
	if selected.model == "" {
		return selection{}, errUnavailable
	}
	return selected, nil
}

func (c *client) SetModelSettings(ctx context.Context, q model.Set) (model.Snapshot, error) {
	var zero model.Snapshot
	id := nativeID(q.SessionID)
	if !q.Valid() || id == "" {
		return zero, errUnavailable
	}
	unlock, err := c.sessions.acquire(ctx, id)
	if err != nil {
		return zero, err
	}
	defer unlock()
	before, err := c.readSettings(ctx, id, true)
	if err != nil || !before.model.Writable || before.model.Revision != q.Revision {
		return zero, errUnavailable
	}
	rows, err := c.providerCatalog(ctx, before.provider)
	if err != nil {
		return zero, err
	}
	target, err := resolveSelection(rows, q)
	if err != nil {
		return zero, err
	}
	fields := object{}
	if q.Fast != nil {
		if before.provider == "" || before.model.Fast == nil || !fastModel(rows, target.model) {
			return zero, errUnavailable
		}
		// Changing speed alone must not turn an implicit effort into an
		// explicit default, nor rewrite a concurrent model selection.
		if target.model == before.model.Model && q.Effort == "" {
			target.effort = before.model.Effort
		}
		if *q.Fast != *before.model.Fast || target.model != before.model.Model {
			fields["serviceTier"] = serviceTier(*q.Fast)
		}
	}
	if target.model != before.model.Model || target.effort != before.model.Effort {
		fields["model"] = target.model
		if target.effort != "" {
			fields["effort"] = target.effort
		}
	}
	if len(fields) == 0 {
		return catalogSnapshot(before.model, rows), nil
	}
	now, err := c.updateSettings(ctx, id, q.Revision, fields)
	if err != nil || now.model.Model != target.model || target.effort != "" && now.model.Effort != target.effort ||
		q.Fast != nil && (now.model.Fast == nil || *now.model.Fast != *q.Fast) ||
		now.provider != before.provider || now.key != before.key {
		return zero, errUnavailable
	}
	return catalogSnapshot(now.model, rows), nil
}
