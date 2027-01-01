package agentpanel

import (
	"context"
	"slices"

	ac "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/google/uuid"
)

// Command is an in-process sum type for the existing 034 editor. It is not
// an HTTP message. Exactly one operation and its original key are required.
// Evidence registration and human edit proof remain on the 034 channel.
type Command struct {
	Key, ChangeUUID string
	Save            *ac.Manual
	Propose         *ac.Proposal
	Edit            *ac.Edit
	Decide          *ac.Decision
}
type Result struct {
	Change  *ac.ChangeSet
	Receipt *ac.Receipt
}

func (r *rendered) permits(op ac.Operation, mode string) bool {
	slot, ok := r.bind[op.SlotKey]
	if !ok {
		return false
	}
	grants := r.model.Grants[op.SlotKey]
	if !slices.Contains(grants, mode) || !slices.Contains(grants, op.Action) {
		return false
	}
	p := slot.Definition.Policy
	if mode == "save" && p.Confirmation != "manual_save" || !slices.Contains(p.Sources, "manual") {
		return false
	}
	if slot.Locked {
		return op.Action == "unlock" && p.Lockable
	}
	switch op.Action {
	case "set", "update":
		return p.Editable && op.Definition == nil
	case "clear":
		return p.Clearable
	case "remove":
		return p.Removable && slot.Origin == "dynamic" && !slot.Definition.Required
	case "lock":
		return p.Lockable
	case "restore":
		return slices.Contains(grants, "history")
	}
	return false
}

func (r *rendered) authorize(cmd Command) error {
	n := 0
	for _, ok := range []bool{cmd.Save != nil, cmd.Propose != nil, cmd.Edit != nil, cmd.Decide != nil} {
		if ok {
			n++
		}
	}
	if n != 1 || !ac.UUID(cmd.Key) || cmd.Key == uuid.Nil.String() {
		return failure("invalid_panel")
	}
	if cmd.Save != nil || cmd.Propose != nil {
		if cmd.ChangeUUID != "" {
			return failure("invalid_panel")
		}
		p, mode := cmd.Propose, "propose"
		if cmd.Save != nil {
			if ac.Validate("changeset.Manual", cmd.Save) != nil || !cmd.Save.Acknowledged {
				return failure("invalid_panel")
			}
			p, mode = &cmd.Save.Proposal, "save"
		} else if ac.Validate("changeset.Proposal", p) != nil {
			return failure("invalid_panel")
		}
		if p.DefinitionRevision != r.view.DefinitionRevision {
			return failure("stale_view")
		}
		seen := map[string]bool{}
		for _, op := range p.Operations {
			if seen[op.SlotKey] || !r.permits(op, mode) {
				return failure("forbidden")
			}
			seen[op.SlotKey] = true
		}
		return nil
	}
	if !identifier(cmd.ChangeUUID) {
		return failure("invalid_panel")
	}
	fields := map[string]ac.Operation{}
	for _, c := range r.model.Changes {
		if c.ChangeUUID == cmd.ChangeUUID {
			for _, it := range c.Items {
				fields[it.ItemUUID] = it.Operation
			}
		}
	}
	if e := cmd.Edit; e != nil {
		if ac.Validate("changeset.Edit", e) != nil {
			return failure("invalid_panel")
		}
		if fields[e.ItemUUID].SlotKey != e.Operation.SlotKey || !r.permits(e.Operation, "edit") {
			return failure("forbidden")
		}
		return nil
	}
	if ac.Validate("changeset.Decision", cmd.Decide) != nil {
		return failure("invalid_panel")
	}
	for _, id := range cmd.Decide.ItemUUIDs {
		op, ok := fields[id]
		grants := r.model.Grants[op.SlotKey]
		if !ok || !slices.Contains(grants, cmd.Decide.Action) || cmd.Decide.Action == "confirm" && !slices.Contains(grants, op.Action) {
			return failure("forbidden")
		}
	}
	return nil
}
func (r *rendered) validChange(c *ac.ChangeSet) bool {
	if c == nil || c.ContextUUID != r.view.ContextUUID || c.DefinitionRevision != r.view.DefinitionRevision || ac.Validate("changeset", c) != nil {
		return false
	}
	for _, item := range c.Items {
		if _, ok := r.bind[item.Operation.SlotKey]; !ok {
			return false
		}
	}
	return true
}
func (r *rendered) validResult(cmd Command, out Result) bool {
	if cmd.Propose != nil || cmd.Edit != nil {
		if !r.validChange(out.Change) {
			return false
		}
		if cmd.Propose != nil {
			return out.Change.BaseRevision == cmd.Propose.ExpectedRevision && out.Change.Version == 1 && len(out.Change.Items) == len(cmd.Propose.Operations)
		}
		return out.Change.ChangeUUID == cmd.ChangeUUID && out.Change.Version == cmd.Edit.ExpectedChangeVersion+1
	}
	a := out.Receipt
	if a == nil || a.ContextUUID != r.view.ContextUUID || a.ReceiptUUID == uuid.Nil.String() {
		return false
	}
	if cmd.Save != nil {
		return ac.Validate("receipt.Manual", a) == nil && a.Revision == cmd.Save.ExpectedRevision+1 && len(a.RevisionUUIDs) == len(cmd.Save.Operations)
	}
	if ac.Validate("receipt", a) != nil || !r.validChange(a.Change) || a.Change.ChangeUUID != cmd.ChangeUUID {
		return false
	}
	d := cmd.Decide
	for _, prev := range r.model.Changes {
		if prev.ChangeUUID != cmd.ChangeUUID {
			continue
		}
		if len(prev.Items) != len(a.Change.Items) {
			return false
		}
		keys := map[string]string{}
		for _, it := range prev.Items {
			keys[it.ItemUUID] = it.Operation.SlotKey
		}
		for _, it := range a.Change.Items {
			if keys[it.ItemUUID] != it.Operation.SlotKey {
				return false
			}
		}
	}
	if a.Change.Version != d.ExpectedChangeVersion+1 || a.Change.BaseRevision != d.ExpectedRevision {
		return false
	}
	revision, count, selected, rest := d.ExpectedRevision, 0, "rejected", "pending"
	if d.Action == "confirm" {
		revision++
		count = len(d.ItemUUIDs)
		selected, rest = "confirmed", "conflicted"
	}
	if a.Revision != revision || len(a.RevisionUUIDs) != count {
		return false
	}
	seen := map[string]bool{}
	n := 0
	for _, it := range a.Change.Items {
		if seen[it.ItemUUID] {
			return false
		}
		seen[it.ItemUUID] = true
		if slices.Contains(d.ItemUUIDs, it.ItemUUID) {
			if it.Status != selected {
				return false
			}
			n++
		} else if it.Status != rest && (d.ExpectedChangeVersion == 1 || it.Status != "rejected") {
			return false
		}
	}
	return n == len(d.ItemUUIDs)
}
func (h *Host) Perform(ctx context.Context, id, panel string, cmd Command) (Result, error) {
	v, err := h.selectPanel(ctx, id, panel)
	if err != nil {
		return Result{}, err
	}
	r := v.render
	if r.model.ReadOnly || r.view.Scope == "run" || h.port.Manager == nil || h.port.Human == nil || !h.port.Human(ctx, v.snap.Identity) {
		return Result{}, failure("forbidden")
	}
	if err = r.authorize(cmd); err != nil {
		return Result{}, err
	}
	c := r.view.ContextUUID
	mgr, err := h.port.Manager(ctx, v.snap.Identity, c)
	if err != nil {
		return Result{}, h.authorityError(id, err)
	}
	if mgr == nil {
		return Result{}, failure("unavailable")
	}
	// Do not reject an old expected_revision here. The manager must check
	// idempotent replays before comparing the current fact or item version.
	var result Result
	var receipt ac.Receipt
	var change ac.ChangeSet
	switch {
	case cmd.Save != nil:
		receipt, err = mgr.SaveManual(ctx, c, cmd.Key, *cmd.Save)
		result.Receipt = &receipt
	case cmd.Propose != nil:
		change, err = mgr.ProposeChange(ctx, c, cmd.Key, *cmd.Propose)
		result.Change = &change
	case cmd.Edit != nil:
		change, err = mgr.EditChange(ctx, c, cmd.ChangeUUID, cmd.Key, *cmd.Edit)
		result.Change = &change
	case cmd.Decide != nil:
		receipt, err = mgr.DecideChange(ctx, c, cmd.ChangeUUID, cmd.Key, *cmd.Decide)
		result.Receipt = &receipt
	}
	if err != nil {
		return Result{}, h.authorityError(id, err)
	}
	if !r.validResult(cmd, result) {
		return Result{}, failure("invalid_panel")
	}
	if err := ctx.Err(); err != nil {
		return Result{}, err
	}
	changeResult := result.Change
	if result.Receipt != nil {
		changeResult = result.Receipt.Change
	}
	if err := h.allowResult(ctx, v, changeResult); err != nil {
		h.Invalidate(id)
		return Result{}, err
	}
	// A successful receipt still needs a fresh authorized read. The SDK never
	// mutates the snapshot or calls a business action in response to a write.
	return result, nil
}

// Reauthorize after a possibly slow manager call. Resolving the last
// pending item can legitimately remove this entire panel. Its visibility
// condition must not prevent delivery of the complete 034 receipt.
func (h *Host) allowResult(ctx context.Context, v selection, c *ac.ChangeSet) error {
	latest, err := h.load(ctx, v.request)
	if err != nil {
		return err
	}
	if latest.Identity != v.snap.Identity || latest.Release.Digest != v.snap.Release.Digest || latest.Release.DependencyDigest != v.snap.Release.DependencyDigest {
		return failure("stale_view")
	}
	p := v.render.panel
	model, ok := latest.usable(p.ID)
	if !ok || model.Context.ContextUUID != v.render.view.ContextUUID || sourceOf(model.Context) != p.Source || model.Context.Owner.Scope != p.Scope {
		return failure("forbidden")
	}
	if latest.Tenant != nil && (latest.Tenant.Layer != "tenant" || latest.Tenant.ManifestDigest != latest.Release.Digest) {
		return failure("stale_view")
	}
	_, _, disabled, hidden, _ := orderFor(p, latest.Tenant, nil)
	if disabled {
		return failure("forbidden")
	}
	if c != nil {
		if c.OwnerUUID != latest.Identity.SubjectUUID {
			return failure("forbidden")
		}
		for _, item := range c.Items {
			k := item.Operation.SlotKey
			if !readable(model, k) || slices.Contains(hidden, k) {
				return failure("forbidden")
			}
		}
	}
	return ctx.Err()
}
