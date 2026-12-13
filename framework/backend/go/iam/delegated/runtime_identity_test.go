package delegated

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/iam/contracts"
	iamerrors "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/iam/errors"
	"github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/realtime"
)

func TestRuntimeIdentityConcurrentTicketAndHandleExchange(t *testing.T) {
	var issued, resolved, reads atomic.Int32
	var grants sync.Map
	tenantB := "33333333-3333-4333-8333-333333333333"
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var req struct {
			Capability string `json:"capability_id"`
			Protocol   string `json:"preferred_protocol"`
			Payload    struct {
				Body struct {
					Operation string            `json:"operation"`
					Request   map[string]string `json:"request"`
					Token     string            `json:"access_token"`
				} `json:"body"`
			} `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Error(err)
			return
		}
		body := req.Payload.Body
		auth := r.Header.Get("Authorization")
		if !strings.HasPrefix(auth, "Bearer runtime-") || r.Header.Get("X-Tenant-UUID") != "" || r.URL.RawQuery != "" ||
			r.URL.Path != "/api/v1/tenant/invocations" || req.Capability != contracts.IdentityContextCapability ||
			req.Protocol != "core_internal" || len(body.Request) != 2 {
			t.Error("unexpected request scope")
			return
		}
		proof := body.Request["context_ticket"]
		exchange, resolve, schema := "exchange_request_credential", "resolve_request_identity", contracts.IdentityQuerySchema
		if handle := body.Request["ws_revalidation_handle"]; handle != "" {
			proof = handle
			exchange, resolve, schema = "exchange_ws_credential", "revalidate_ws_identity", contracts.WSIdentityQuerySchema
		}
		if proof == "" || body.Request["schema"] != schema {
			t.Error("invalid proof")
			return
		}
		binding := proof + "|" + auth + "|" + r.Header.Get("X-Request-ID")
		switch body.Operation {
		case exchange:
			if body.Token != "" {
				t.Error("unexpected scoped token on exchange")
				return
			}
			token := fmt.Sprintf("pxic_v1_%043d", issued.Add(1))
			grants.Store(token, binding)
			writeIdentity(w, map[string]any{"schema": identityCredentialSchema, "access_token": token, "expires_at": time.Now().Add(24 * time.Second)})
		case resolve:
			v, ok := grants.LoadAndDelete(body.Token)
			if !ok || v != binding {
				t.Error("credential reused or bound to a different proof, STS or request")
				return
			}
			resolved.Add(1)
			if proof == testWSHandle {
				writeIdentity(w, wsWireIdentity(contracts.WSIdentityResultSchema))
				return
			}
			identity := validIdentity()
			if proof != identityTicket {
				identity.TenantUUID = tenantB
			}
			writeIdentity(w, identity)
		default:
			t.Error("unknown identity operation")
		}
	}))
	defer server.Close()
	client, err := NewRuntimeIdentityClient(CoreClientConfig{PluginID: identityPlugin, BaseURL: server.URL, Tokens: TokenProviderFunc(func(context.Context) (string, error) {
		return fmt.Sprintf("runtime-%d", reads.Add(1)), nil
	})})
	if err != nil {
		t.Fatal(err)
	}
	var wg sync.WaitGroup
	const total = 18
	for n := 0; n < total; n++ {
		wg.Add(1)
		go func(n int) {
			defer wg.Done()
			ctx := WithRequestMetadata(context.Background(), RequestMetadata{RequestID: fmt.Sprintf("request-%d", n)})
			if n%3 == 2 {
				result, err := client.RevalidateWSIdentity(ctx, contracts.WSIdentityQuery{Handle: testWSHandle})
				if err != nil || result == nil || result.TenantUUID != identityTenant {
					t.Errorf("ws: %v", err)
				}
				return
			}
			ticket, want := identityTicket, identityTenant
			if n%3 == 1 {
				ticket, want = "pxctx_v1_"+strings.Repeat("b", 43), tenantB
			}
			result, err := client.ResolveDelegatedIdentity(ctx, contracts.DelegatedIdentityQuery{ContextTicket: ticket})
			if err != nil || result == nil || result.TenantUUID != want {
				t.Errorf("ticket: %v", err)
			}
		}(n)
	}
	wg.Wait()
	if reads.Load() != total || issued.Load() != total || resolved.Load() != total {
		t.Fatal("expected one STS read and one exchange per request")
	}
}

func TestRuntimeIdentityExchangeDoesNotFallBack(t *testing.T) {
	token := "pxic_v1_" + strings.Repeat("z", 43)
	for _, test := range []string{"denied", "unavailable", "expired", "overlong", "unknown_schema", "invalid_token", "extra_field"} {
		t.Run(test, func(t *testing.T) {
			var calls atomic.Int32
			server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				calls.Add(1)
				response := map[string]any{"schema": identityCredentialSchema, "access_token": token, "expires_at": time.Now().Add(30 * time.Second)}
				switch test {
				case "denied":
					w.WriteHeader(403)
					_ = json.NewEncoder(w).Encode(map[string]any{"code": 403, "error_code": "IAM_CONTEXT_TENANT_FORBIDDEN", "message": identityTicket})
					return
				case "unavailable":
					w.WriteHeader(503)
					_ = json.NewEncoder(w).Encode(map[string]any{"error_code": "plugin_purchase_unavailable"})
					return
				case "expired":
					response["expires_at"] = time.Now().Add(-time.Second)
				case "overlong":
					response["expires_at"] = time.Now().Add(time.Minute)
				case "unknown_schema":
					response["schema"] = "unknown"
				case "invalid_token":
					response["access_token"] = "invalid"
				case "extra_field":
					response["tenant_uuid"] = identityTenant
				}
				writeIdentity(w, response)
			}))
			defer server.Close()
			client, err := NewRuntimeIdentityClient(CoreClientConfig{PluginID: identityPlugin, BaseURL: server.URL, Tokens: TokenProviderFunc(func(context.Context) (string, error) { return "server-owned", nil })})
			if err != nil {
				t.Fatal(err)
			}
			_, err = client.ResolveDelegatedIdentity(context.Background(), contracts.DelegatedIdentityQuery{ContextTicket: identityTicket})
			if err == nil || calls.Load() != 1 || strings.Contains(err.Error(), identityTicket) || strings.Contains(err.Error(), token) {
				t.Fatal("invalid exchange must stop without leaking credentials")
			}
			want, status := iamerrors.CodeIdentityResponseInvalid, 502
			switch test {
			case "denied":
				want, status = "IAM_CONTEXT_TENANT_FORBIDDEN", 403
			case "unavailable":
				want, status = "plugin_purchase_unavailable", 503
			}
			if iamerrors.CodeOf(err) != want || iamerrors.StatusCode(err) != status {
				t.Fatalf("unexpected error: %v", err)
			}
		})
	}
}

func TestRuntimeWSLeaseIsolation(t *testing.T) {
	const tenantB = "33333333-3333-4333-8333-333333333333"
	handleB := "pxwsi_v1_" + strings.Repeat("b", 43)
	tenants := map[string]string{testWSHandle: identityTenant, handleB: tenantB}
	var revoked, mismatch atomic.Bool
	var exchanges, resolutions atomic.Int32
	var grants sync.Map
	deadline := time.Now().UTC().Add(time.Hour)
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var request struct {
			Payload struct {
				Body struct {
					Operation string            `json:"operation"`
					Request   map[string]string `json:"request"`
					Token     string            `json:"access_token"`
				} `json:"body"`
			} `json:"payload"`
		}
		if err := json.NewDecoder(r.Body).Decode(&request); err != nil {
			t.Error(err)
			return
		}
		body := request.Payload.Body
		handle := body.Request["ws_revalidation_handle"]
		if tenants[handle] == "" || body.Request["schema"] != contracts.WSIdentityQuerySchema || len(body.Request) != 2 {
			t.Error("WS_REQUEST_INVALID")
			return
		}
		switch body.Operation {
		case "exchange_ws_credential":
			token := fmt.Sprintf("pxic_v1_%043d", exchanges.Add(1))
			grants.Store(token, handle)
			writeIdentity(w, map[string]any{"schema": identityCredentialSchema, "access_token": token, "expires_at": time.Now().Add(20 * time.Second)})
		case "revalidate_ws_identity":
			resolutions.Add(1)
			if bound, ok := grants.LoadAndDelete(body.Token); !ok || bound != handle {
				t.Error("WS_GRANT_MISMATCH")
				return
			}
			// Revocation after credential issuance must still close only this lease.
			if revoked.Load() && handle == testWSHandle {
				w.WriteHeader(403)
				_ = json.NewEncoder(w).Encode(map[string]any{"error_code": "plugin_entitlement_inactive", "message": handle})
				return
			}
			v := wsWireIdentity(contracts.WSIdentityResultSchema)
			v["tenant_uuid"] = tenants[handle]
			v["user_session_expires_at"], v["ws_revalidation_expires_at"], v["proof_expires_at"] = deadline, deadline, deadline
			v["ws_revalidation_handle"] = handle
			if mismatch.Load() {
				v["ws_revalidation_handle"] = testWSHandle
			}
			writeIdentity(w, v)
		default:
			t.Error("WS_OPERATION_INVALID")
		}
	}))
	defer server.Close()
	client, err := NewRuntimeIdentityClient(CoreClientConfig{PluginID: identityPlugin, BaseURL: server.URL, Tokens: TokenProviderFunc(func(context.Context) (string, error) { return "runtime", nil })})
	if err != nil {
		t.Fatal(err)
	}
	lifecycle := realtime.NewIdentityLifecycle()
	defer lifecycle.Close()
	open := func(handle string) *realtime.IdentityLease {
		v := validIdentity()
		v.TenantUUID, v.Transport = tenants[handle], "ws_upgrade"
		v.UserSessionExpiresAt, v.WSRevalidationExpiresAt, v.WSRevalidationHandle = deadline, &deadline, handle
		lease, err := lifecycle.Open(realtime.IdentityLeaseOptions{
			Revalidator: client, Identity: &v, PluginID: identityPlugin, TTL: time.Minute, ObservedRevision: lifecycle.Revision(),
			AuthorizeTopic: func(id *contracts.DelegatedIdentity, topic string) bool {
				return id.TenantUUID == tenants[handle] && topic == "templates"
			},
			Close: func(string) {},
		})
		if err != nil {
			t.Fatal(err)
		}
		return lease
	}
	a, b := open(testWSHandle), open(handleB)
	ctx := context.Background()
	for _, lease := range []*realtime.IdentityLease{a, b} {
		if err := lease.AuthorizeTopic(ctx, "templates"); err != nil {
			t.Fatal(err)
		}
	}
	revoked.Store(true)
	if err := a.AuthorizeTopic(ctx, "templates"); iamerrors.CodeOf(err) != "plugin_entitlement_inactive" || iamerrors.StatusCode(err) != 403 || a.CheckActive(ctx) == nil {
		t.Fatal("WS_REVOCATION_NOT_ENFORCED")
	}
	if err := b.AuthorizeTopic(ctx, "templates"); err != nil {
		t.Fatal(err)
	}
	mismatch.Store(true)
	if err := b.AuthorizeTopic(ctx, "templates"); iamerrors.CodeOf(err) != "IAM_WS_IDENTITY_MISMATCH" || b.CheckActive(ctx) == nil {
		t.Fatal("WS_WRONG_HANDLE_ACCEPTED")
	}
	if exchanges.Load() != 5 || resolutions.Load() != 5 {
		t.Fatal("WS_GRANT_REUSED")
	}
}

func TestRuntimeIdentitySTSFailureStopsBeforeExchange(t *testing.T) {
	server := httptest.NewServer(http.HandlerFunc(func(http.ResponseWriter, *http.Request) { t.Error("UNEXPECTED_EXCHANGE") }))
	defer server.Close()
	for _, tc := range []struct {
		code   string
		status int
	}{
		{iamerrors.CodeServiceCredentialInvalid, 401},
		{"IAM_CONTEXT_SERVICE_FORBIDDEN", 403},
		{iamerrors.CodeContextUnavailable, 503},
	} {
		client, err := NewRuntimeIdentityClient(CoreClientConfig{BaseURL: server.URL, PluginID: identityPlugin, Tokens: TokenProviderFunc(func(context.Context) (string, error) {
			return "unusable", iamerrors.New(tc.code, identityTicket)
		})})
		if err != nil {
			t.Fatal(err)
		}
		_, err = client.ResolveDelegatedIdentity(context.Background(), contracts.DelegatedIdentityQuery{ContextTicket: identityTicket})
		if iamerrors.CodeOf(err) != tc.code || iamerrors.StatusCode(err) != tc.status || strings.Contains(err.Error(), identityTicket) {
			t.Fatal("RUNTIME_STS_ERROR_INVALID")
		}
	}
}
