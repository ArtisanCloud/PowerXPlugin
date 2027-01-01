package agentcontext

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/http"
	"os"
	"strings"
	"testing"

	ac "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext"
	"github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/adapter"
	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/powerx/capability"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
)

type roundTrip func(*http.Request) (*http.Response, error)

func (f roundTrip) RoundTrip(r *http.Request) (*http.Response, error) { return f(r) }

func TestSTSOnly(t *testing.T) {
	ctx := t.Context()
	uid := uuid.NewString()
	s := ac.Scope{Target: ac.Target{Authority: "core", Env: "dev", ProjectUUID: uuid.NewString(), ContextUUID: uuid.NewString(), InstallationUUID: uuid.NewString(), TenantUUID: uuid.NewString()}, Principal: ac.Principal{Kind: "service_actor", UUID: uid, SessionKind: "service", SessionUUID: uuid.NewString()}, ActorUUID: uid}
	auth := func(_ context.Context, m v1.Method) (adapter.ServiceGrant, error) {
		return adapter.ServiceGrant{Scope: s, PluginVersion: "1.0.0", Capability: m.Capability}, nil
	}
	sts := capability.TokenProviderFunc(func(context.Context) (string, error) { return "fixture", nil })
	_, err := NewService(capability.Config{APIKey: "fixture"}, sts, nil, auth)
	require.ErrorIs(t, err, ac.Forbidden)
	_, err = NewService(capability.Config{BearerToken: "fixture"}, sts, nil, auth)
	require.ErrorIs(t, err, ac.Forbidden)
	v := v1.Context{ContextUUID: s.ContextUUID, TenantUUID: s.TenantUUID, Owner: v1.Owner{Scope: "object", ProjectUUID: s.ProjectUUID}, Authority: "core", SkillID: "demo.test", SkillVersion: "1.0.0", DefinitionRevision: uuid.NewString()}
	response := map[string]any{"protocol_used": "core_internal", "fallback_used": false, "status": "completed", "result": v}
	h := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
		require.Equal(t, "Bearer fixture", r.Header.Get("Authorization"))
		require.Equal(t, "/api/v1/tenant/invocations", r.URL.Path)
		var input capability.InvokeInput
		require.NoError(t, json.NewDecoder(r.Body).Decode(&input))
		require.Equal(t, "agent_context:service_read", input.CapabilityID)
		require.Equal(t, "core_internal", input.PreferredProtocol)
		require.Equal(t, map[string]any{"method": "INVOKE", "endpoint": "core://agent-context/v1/GetContext", "body": map[string]any{"contract": v1.Version, "context_uuid": s.ContextUUID}}, input.Payload)
		b, e := json.Marshal(map[string]any{"data": response})
		require.NoError(t, e)
		return &http.Response{StatusCode: 200, Body: io.NopCloser(strings.NewReader(string(b))), Header: http.Header{}}, nil
	})}
	client, err := NewService(capability.Config{BaseURL: "https://core.invalid"}, sts, h, auth)
	require.NoError(t, err)
	got, err := client.GetContext(ctx, s.ContextUUID)
	require.NoError(t, err)
	require.Equal(t, v, got)
	// The invocation envelope's result is authoritative even if an echoed
	// request payload contains a value with the same name.
	response["payload"] = map[string]any{"result": map[string]any{"context_uuid": uuid.NewString()}}
	got, err = client.GetContext(ctx, s.ContextUUID)
	require.NoError(t, err)
	require.Equal(t, v, got)
	response["status"] = "succeeded"
	_, err = client.GetContext(ctx, s.ContextUUID)
	require.ErrorIs(t, err, ac.Unavailable)
	response["status"] = "completed"
	response["payload"] = map[string]any{"result": v}
	delete(response, "result")
	_, err = client.GetContext(ctx, s.ContextUUID)
	require.ErrorIs(t, err, ac.InvalidState)
	response["result"] = map[string]any{"result": v}
	_, err = client.GetContext(ctx, s.ContextUUID)
	require.ErrorIs(t, err, ac.InvalidState)
	response["result"] = v
	response["fallback_used"] = true
	_, err = client.GetContext(ctx, s.ContextUUID)
	require.ErrorIs(t, err, ac.Unavailable)
	delete(response, "fallback_used")
	_, err = client.GetContext(ctx, s.ContextUUID)
	require.ErrorIs(t, err, ac.Unavailable)
}

// Run every frozen service response through the capability HTTP decoder, not
// only the typed adapter. The payload in an invocation is the original input.
func TestCompletedServiceEnvelopes(t *testing.T) {
	raw, err := os.ReadFile("../../agentcontext/testdata/service.json")
	require.NoError(t, err)
	var samples map[string]struct{ Input, Output json.RawMessage }
	require.NoError(t, json.Unmarshal(raw, &samples))
	require.Len(t, samples, 11)
	for op, rec := range samples {
		t.Run(op, func(t *testing.T) {
			method, ok := v1.Lookup("service:" + op)
			require.True(t, ok)
			var key struct {
				Value string `json:"idempotency_key"`
			}
			require.NoError(t, json.Unmarshal(rec.Input, &key))
			sts := capability.TokenProviderFunc(func(context.Context) (string, error) { return "fixture", nil })
			httpClient := &http.Client{Transport: roundTrip(func(r *http.Request) (*http.Response, error) {
				require.Equal(t, "Bearer fixture", r.Header.Get("Authorization"))
				require.Equal(t, http.MethodPost, r.Method)
				var input capability.InvokeInput
				require.NoError(t, json.NewDecoder(r.Body).Decode(&input))
				require.Equal(t, method.Capability, input.CapabilityID)
				require.Equal(t, method.Binding, input.PreferredProtocol)
				require.Equal(t, key.Value, input.IdempotencyKey)
				require.Equal(t, method.Endpoint, input.Payload["endpoint"])
				require.Equal(t, method.Method, input.Payload["method"])
				b, err := json.Marshal(input.Payload["body"])
				require.NoError(t, err)
				require.JSONEq(t, string(rec.Input), string(b))
				envelope, err := json.Marshal(map[string]any{"code": 200, "data": map[string]any{
					"status": "completed", "protocol_used": method.Binding, "fallback_used": false,
					"payload": input.Payload, "result": rec.Output,
				}})
				require.NoError(t, err)
				return &http.Response{StatusCode: http.StatusOK, Header: http.Header{}, Body: io.NopCloser(bytes.NewReader(envelope))}, nil
			})}
			c, err := capability.NewClientWithTokenProvider(capability.Config{BaseURL: "https://core.invalid"}, sts, httpClient)
			require.NoError(t, err)
			got, err := (transport{c}).Invoke(t.Context(), method, rec.Input)
			require.NoError(t, err)
			require.NoError(t, v1.Decode("service:"+op+".output", got, nil))
			require.JSONEq(t, string(rec.Output), string(got))
		})
	}
}
