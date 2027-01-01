// Package agentcontext connects the typed v1 service adapter to PowerX's
// existing capability client. Only a tenant-scoped STS provider is accepted.
package agentcontext

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"

	ac "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext"
	"github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/adapter"
	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
	"github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/powerx/capability"
)

type transport struct{ c *capability.Client }

func NewService(cfg capability.Config, sts capability.TokenProvider, httpClient *http.Client, auth adapter.ServiceAuth) (*adapter.Service, error) {
	if cfg.APIKey != "" || cfg.BearerToken != "" || cfg.AuthScheme != "" && !strings.EqualFold(cfg.AuthScheme, "Bearer") || sts == nil {
		return nil, ac.Forbidden
	}
	c, err := capability.NewClientWithTokenProvider(cfg, sts, httpClient)
	if err != nil {
		return nil, err
	}
	return adapter.NewService(auth, transport{c})
}

func (t transport) Invoke(ctx context.Context, method v1.Method, body json.RawMessage) (json.RawMessage, error) {
	var key struct {
		Value string `json:"idempotency_key"`
	}
	if json.Unmarshal(body, &key) != nil {
		return nil, ac.InvalidRequest
	}
	r, err := t.c.Invoke(ctx, capability.InvokeInput{CapabilityID: method.Capability, PreferredProtocol: method.Binding,
		IdempotencyKey: key.Value, Payload: map[string]any{"method": method.Method, "endpoint": method.Endpoint, "body": body}})
	if err != nil {
		var failure *capability.HTTPError
		if errors.As(err, &failure) {
			var remote v1.Failure
			if v1.Decode("error", []byte(failure.Body), &remote) == nil && remote.Code == failure.StatusCode {
				return nil, &remote
			}
		}
		return nil, ac.Unavailable
	}
	if !r.HasRoutingEvidence() || r.ProtocolUsed != method.Binding || r.FallbackUsed || r.Status != "completed" {
		return nil, ac.Unavailable
	}
	if r.Result == nil {
		return nil, ac.InvalidState
	}
	raw, err := json.Marshal(r.Result)
	if err != nil {
		return nil, ac.InvalidState
	}
	return raw, nil
}
