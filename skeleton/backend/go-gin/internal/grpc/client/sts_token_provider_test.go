package client

import (
	"context"
	"fmt"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	iamerrors "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/iam/errors"
	"google.golang.org/grpc/codes"
	"google.golang.org/grpc/status"
)

func TestRuntimeTokenUsesOnlyProcessSTS(t *testing.T) {
	const tenant = "11111111-1111-4111-8111-111111111111"
	var exchanges atomic.Int32
	client := &PowerXServiceClient{tenantUUID: tenant, token: "static-capability"}
	provider := NewPowerXSTSTokenProvider(client)
	ctx := context.Background()
	if tok, err := provider.RuntimeToken(ctx); tok != "" || iamerrors.CodeOf(err) != iamerrors.CodeAdapterNotBound {
		t.Fatal("STATIC_TOKEN_USED")
	}
	client.tm = NewTokenManager("plugin."+tenant, "fixture", "powerx:api", "access", 30*time.Second,
		func(_ context.Context, req *STSExchangeRequest) (*STSExchangeResponse, error) {
			if req.ClientID != "plugin."+tenant {
				t.Error("STS_TENANT_CHANGED")
			}
			return &STSExchangeResponse{AccessToken: fmt.Sprintf("process-%d", exchanges.Add(1)), ExpiresIn: 30}, nil
		})
	for generation := 1; generation <= 2; generation++ {
		var wg sync.WaitGroup
		for i := 0; i < 24; i++ {
			wg.Add(1)
			go func() {
				defer wg.Done()
				tok, err := provider.RuntimeToken(ctx)
				if err != nil || tok != fmt.Sprintf("process-%d", generation) {
					t.Error("RUNTIME_STS_MISMATCH")
				}
			}()
		}
		wg.Wait()
		if exchanges.Load() != int32(generation) || client.GetTenantUUID() != tenant || client.GetToken() != "static-capability" {
			t.Fatal("STS_STATE_CHANGED")
		}
		client.tm.expiry = time.Now().Add(-time.Second)
		client.tm.refreshAt = client.tm.expiry
	}
}

func TestRuntimeTokenRejectsFailedExchange(t *testing.T) {
	for _, tc := range []struct {
		code codes.Code
		want string
	}{
		{codes.Unauthenticated, iamerrors.CodeServiceCredentialInvalid},
		{codes.PermissionDenied, "IAM_CONTEXT_SERVICE_FORBIDDEN"},
		{codes.Unavailable, iamerrors.CodeContextUnavailable},
		{codes.OK, iamerrors.CodeContextUnavailable}, // no expiry
	} {
		t.Run(tc.code.String(), func(t *testing.T) {
			client := &PowerXServiceClient{token: "static-capability"}
			client.tm = NewTokenManager("plugin", "fixture", "powerx:api", "access", time.Minute,
				func(context.Context, *STSExchangeRequest) (*STSExchangeResponse, error) {
					return &STSExchangeResponse{AccessToken: "invalid"}, status.Error(tc.code, "private")
				})
			tok, err := NewPowerXSTSTokenProvider(client).RuntimeToken(context.Background())
			if tok != "" || iamerrors.CodeOf(err) != tc.want || client.tm.HasValid() {
				t.Fatal("STS_ERROR_MISMATCH")
			}
		})
	}
}
