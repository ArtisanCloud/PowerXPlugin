package agentcontext

import (
	"encoding/json"
	"testing"
	"time"

	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type vector struct {
	Name    string         `json:"name"`
	Request string         `json:"request"`
	Given   map[string]any `json:"given"`
	Patch   map[string]any `json:"patch"`
	Expect  string         `json:"expect"`
	Writes  int64          `json:"writes"`
}

// Each fixture sets only the starting conditions. Decisions and side effects
// come from the public Manager, not from a reimplementation of simulate().
func TestTransitionVectors(t *testing.T) {
	cases := fixture[[]vector](t, "transitions")
	require.Len(t, cases, 38)
	for _, v := range cases {
		t.Run(v.Name, func(t *testing.T) {
			r := newRig(t, "media", NewMemoryStore())
			g := v.Given
			def := &r.def.Manifest.Slots[0]
			if g["type"] == "boolean" {
				def.Type = "boolean"
				def.Minimum = nil
				def.Unit = ""
			}
			if c, ok := g["confirmation"].(string); ok {
				def.Policy.Confirmation = c
			}
			r.open()
			eid := r.evidence()
			k := def.Key
			target := uuid.NewString()
			r.mutate(func(s *State) {
				s.Context.Revision = 4
				slot := s.Slots[k]
				if g["origin"] == "dynamic" {
					delete(s.Slots, k)
					k = "custom.extra"
					slot.Definition.Key = k
					slot.Origin = "dynamic"
					slot.Definition.Required = false
					slot.Definition.Policy.Removable = true
				}
				slot.Version = 3
				slot.State = "confirmed"
				slot.Value = float64(60)
				slot.EvidenceUUIDs = []string{eid}
				old := slot
				old.Value = float64(30)
				old.Version = 2
				if g["same_slot"] == false {
					old.SlotUUID = uuid.NewString()
				}
				s.Revisions = append(s.Revisions, v1.Revision{RevisionUUID: target, ContextUUID: r.id, Slot: old, Revision: 3, ActorUUID: r.a.UUID, Action: "update", EvidenceUUIDs: []string{eid}, CommittedAt: timestamp(r.now)})
				if state, ok := g["state"].(string); ok {
					slot.State = state
				}
				if value, ok := g["value"]; ok {
					slot.Value = value
					if value == nil {
						slot.EvidenceUUIDs = []string{}
					}
				}
				if g["locked"] == true {
					slot.Locked = true
				}
				s.Slots[k] = slot
			})
			op := v1.Operation{Action: v.Request, SlotKey: k, ExpectedVersion: 3, EvidenceUUIDs: []string{eid}}
			switch v.Request {
			case "dynamic":
				op = fixture[[]v1.Operation](t, "operations")[0]
				op.EvidenceUUIDs = []string{eid}
			case "propose", "confirm", "reject":
				op.Action = "update"
				fallthrough
			case "set", "update":
				op.Value = float64(45)
				op.Unit = "second"
			case "restore":
				op.RevisionUUID = target
			}
			if value, ok := v.Patch["value"]; ok {
				op.Value = value
			}
			if unit, ok := v.Patch["unit"]; ok {
				op.Unit, _ = unit.(string)
			}
			if ver, ok := v.Patch["expected_version"].(float64); ok {
				op.ExpectedVersion = int64(ver)
			}
			key := uuid.NewString()
			proposal := r.proposal(op)
			var d v1.ChangeSet
			var in v1.Decision
			var first v1.Receipt
			if v.Request == "confirm" || v.Request == "reject" {
				var e error
				d, e = r.m.ProposeChange(r.ctx, r.id, uuid.NewString(), proposal)
				require.NoError(t, e)
				r.mutate(func(s *State) {
					draft := s.Changes[d.ChangeUUID]
					draft.Value.Version = 2
					s.Changes[d.ChangeUUID] = draft
					d = draft.Value
				})
				in = decision(d, v.Request, d.Items[0].ItemUUID)
				if n, ok := v.Patch["expected_revision"].(float64); ok {
					in.ExpectedRevision = int64(n)
				}
				if n, ok := v.Patch["expected_change_version"].(float64); ok {
					in.ExpectedChangeVersion = int64(n)
				}
				if g["replay"] != nil {
					first, e = r.m.DecideChange(r.ctx, r.id, d.ChangeUUID, key, in)
					require.NoError(t, e)
					if g["replay"] == "different" {
						in.Action = "reject"
					}
				}
			}
			a := r.a
			if g["expired"] == true {
				r.now = r.now.Add(30 * time.Minute)
			}
			if g["same_tenant"] == false {
				r.a.TenantUUID = uuid.NewString()
			}
			if g["same_context"] == false {
				r.a.ContextUUID = uuid.NewString()
			}
			if g["owner"] == false {
				r.a.UUID = uuid.NewString()
			}
			if g["allowed"] == false {
				r.denial = Forbidden
			}
			if g["archived"] == true {
				r.a.Archived = true
			}
			if g["available"] == false {
				r.denial = Unavailable
			}
			if g["evidence_valid"] == false {
				r.fingerprint = "2"
			}
			if g["impact_valid"] == false {
				r.impact.BusinessVersion = "2"
			}
			if v.Request == "propose" && g["locked"] == true {
				r.a.Origin = "attachment"
			}
			before, e := r.store.Read(r.ctx, a.Scope, r.id, nil)
			require.NoError(t, e)
			var err error
			var result string
			var rec v1.Receipt
			switch v.Request {
			case "hypothesis":
				sig := fixture[struct {
					Tool []json.RawMessage `json:"tool"`
				}](t, "signals")
				for _, b := range sig.Tool {
					if decode[v1.ModelOutput](t, b).Intent != "hypothesis" {
						continue
					}
					out, x := ValidateModelOutput(r.ctx, b, ModelScope{Keys: []string{decode[v1.ModelOutput](t, b).Assumptions[0].SlotKey}})
					err = x
					if out.Intent == "hypothesis" && out.Proposal == nil {
						result = "preview"
					}
				}
			case "propose":
				var draft v1.ChangeSet
				draft, err = r.m.ProposeChange(r.ctx, r.id, key, proposal)
				if err == nil {
					result = draft.Items[0].Status
				}
			case "confirm", "reject":
				rec, err = r.m.DecideChange(r.ctx, r.id, d.ChangeUUID, key, in)
				if err == nil {
					result = rec.Change.Items[0].Status
					if rec.ReceiptUUID == first.ReceiptUUID {
						require.Equal(t, first, rec)
						result = "receipt"
					}
				}
			default:
				rec, err = r.m.SaveManual(r.ctx, r.id, key, v1.Manual{Proposal: proposal, Acknowledged: true})
			}
			r.a = a
			after := r.read()
			if err != nil {
				result = string(ReasonOf(err))
				require.Equal(t, before, after)
			}
			if result == "" {
				slot := after.Slots[op.SlotKey]
				result = slot.State
				if slot.Locked {
					result = "locked"
				} else if before.Slots[op.SlotKey].Locked {
					result = "unlocked"
				}
			}
			require.Equal(t, v.Expect, result)
			require.Equal(t, v.Writes, after.Context.Revision-before.Context.Revision)
			require.Equal(t, int(v.Writes), len(after.Revisions)-len(before.Revisions))
			commits := 0
			for _, e := range after.Outbox[len(before.Outbox):] {
				if e.Event.Type == "context.committed" {
					commits++
				}
			}
			require.Equal(t, int(v.Writes), commits)
			if v.Writes == 1 {
				require.Len(t, rec.RevisionUUIDs, 1)
				require.True(t, v1.UUID(rec.ReceiptUUID))
			}
			if result == "receipt" {
				require.Equal(t, before, after)
			}
		})
	}
}
