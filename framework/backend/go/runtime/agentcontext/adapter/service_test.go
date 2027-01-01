package adapter

import (
	"context"
	"encoding/json"
	"os"
	"testing"

	ac "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext"
	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type pair struct{ Input, Output json.RawMessage }

func sample[T any](t *testing.T, name string) T {
	t.Helper()
	b, e := os.ReadFile("../testdata/" + name + ".json")
	require.NoError(t, e)
	return parse[T](t, b)
}

func parse[T any](t *testing.T, b []byte) T {
	t.Helper()
	var v T
	require.NoError(t, json.Unmarshal(b, &v))
	return v
}

type mockHost struct {
	t      *testing.T
	method v1.Method
	pair   pair
	calls  int
}

func (h *mockHost) Invoke(_ context.Context, m v1.Method, b json.RawMessage) (json.RawMessage, error) {
	h.calls++
	require.Equal(h.t, h.method, m)
	require.JSONEq(h.t, string(h.pair.Input), string(b))
	return h.pair.Output, nil
}

func TestServiceRejectsAlteredOutputs(t *testing.T) {
	rec := sample[map[string]pair](t, "service")
	c := parse[v1.Context](t, rec["GetContext"].Output)
	p := parse[serviceWrite[v1.Proposal]](t, rec["ProposeChange"].Input)
	d := parse[v1.ChangeSet](t, rec["ProposeChange"].Output)
	s := ac.Scope{Target: ac.Target{ContextUUID: c.ContextUUID}, Principal: ac.Principal{UUID: d.OwnerUUID}}
	project := parse[v1.Project](t, rec["GetProject"].Output)
	s.ProjectUUID = project.ProjectUUID
	s.TenantUUID = project.TenantUUID
	s.Authority = "plugin"
	s.BusinessRef = *project.BusinessRef
	require.True(t, matches(s, projectQuery{v1.Version, s.ProjectUUID}, project))
	project.BusinessRef.ObjectID = uuid.NewString()
	require.False(t, matches(s, projectQuery{v1.Version, s.ProjectUUID}, project))
	require.True(t, matches(s, p, d))
	d.Items[0].Operation.Value = 0
	require.False(t, matches(s, p, d))

	f := parse[serviceWrite[v1.Freeze]](t, rec["FreezeRun"].Input)
	snapshot := parse[v1.Snapshot](t, rec["FreezeRun"].Output)
	require.True(t, matches(s, f, snapshot))
	snapshot.Slots[1] = snapshot.Slots[0]
	require.False(t, matches(s, f, snapshot))
	snapshot.Slots = snapshot.Slots[:1]
	require.False(t, matches(s, f, snapshot))
}

func TestServiceRecordings(t *testing.T) {
	cases := sample[map[string]pair](t, "service")
	require.Len(t, cases, 11)
	c := parse[v1.Context](t, cases["GetContext"].Output)
	b := parse[v1.Binding](t, cases["BindSession"].Output)
	u := parse[v1.ChangeSet](t, cases["GetChange"].Output).OwnerUUID
	scope := ac.Scope{Target: ac.Target{TenantUUID: c.TenantUUID, ProjectUUID: b.ProjectUUID, ContextUUID: c.ContextUUID, Authority: c.Authority,
		Env: "dev", InstallationUUID: uuid.NewString()}, Principal: ac.Principal{Kind: "service_actor", UUID: u, SessionKind: "service", SessionUUID: b.SessionUUID}, ActorUUID: u}
	project := parse[v1.Project](t, cases["GetProject"].Output)
	require.NotNil(t, project.BusinessRef)
	scope.BusinessRef = *project.BusinessRef
	for op, item := range cases {
		t.Run(op, func(t *testing.T) {
			method, ok := v1.Lookup("service:" + op)
			require.True(t, ok)
			require.False(t, method.APIKey)
			host := &mockHost{t, method, item, 0}
			grant := ServiceGrant{scope, method.Capability, "1.0.0"}
			client, e := NewService(func(ctx context.Context, m v1.Method) (ServiceGrant, error) { return grant, nil }, host)
			require.NoError(t, e)
			ctx := t.Context()
			id := c.ContextUUID
			var out any
			switch op {
			case "GetProject":
				out, e = client.GetProject(ctx, b.ProjectUUID)
			case "BindSession":
				r := parse[bindInput](t, item.Input)
				out, e = client.BindSession(ctx, b.ProjectUUID, r.Key, r.Body)
			case "GetContext":
				out, e = client.GetContext(ctx, id)
			case "GetSlot":
				out, e = client.GetSlot(ctx, id, parse[serviceSlot](t, item.Input).SlotUUID)
			case "ListSlots":
				r := parse[serviceList](t, item.Input)
				out, e = client.ListSlots(ctx, id, ac.PageRequest{Cursor: r.Cursor, Limit: r.Limit})
			case "RegisterEvidence":
				r := parse[serviceWrite[v1.Register]](t, item.Input)
				out, e = client.RegisterEvidence(ctx, id, r.Key, r.Body)
			case "GetEvidence":
				out, e = client.GetEvidence(ctx, id, parse[serviceEvidence](t, item.Input).EvidenceUUID)
			case "ProposeChange":
				r := parse[serviceWrite[v1.Proposal]](t, item.Input)
				out, e = client.ProposeChange(ctx, id, r.Key, r.Body)
			case "GetChange":
				out, e = client.GetChange(ctx, id, parse[serviceChange](t, item.Input).ChangeUUID)
			case "FreezeRun":
				r := parse[serviceWrite[v1.Freeze]](t, item.Input)
				out, e = client.FreezeRun(ctx, id, r.Key, r.Body)
			case "GetSnapshot":
				out, e = client.GetSnapshot(ctx, id, parse[serviceSnapshot](t, item.Input).SnapshotUUID)
			default:
				t.Fatal(op)
			}
			require.NoError(t, e)
			require.Equal(t, 1, host.calls)
			raw, err := json.Marshal(out)
			require.NoError(t, err)
			require.JSONEq(t, string(item.Output), string(raw))
			grant.Scope.Kind = "admin_user"
			_, e = client.GetContext(ctx, id)
			require.ErrorIs(t, e, ac.Forbidden)
			require.Equal(t, 1, host.calls)
			for _, disabled := range []string{"SaveManual", "EditChange", "DecideChange", "OpenContext"} {
				_, err = send[any](ctx, client, disabled, struct{}{})
				require.ErrorIs(t, err, ac.Forbidden)
			}
		})
	}
}
