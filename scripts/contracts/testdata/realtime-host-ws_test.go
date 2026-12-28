// Loaded with go test -overlay by scripts/test-realtime-host.mjs.
// Real Core DynamicRouter, isolated claims and plugin peer. No installed plugin.
package router

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	identity "github.com/ArtisanCloud/PowerX/internal/service/plugin_identity"
	"github.com/ArtisanCloud/PowerX/pkg/auth"
	"github.com/ArtisanCloud/PowerX/pkg/corex/iam/reqctx"
	"github.com/gin-gonic/gin"
	"github.com/gorilla/websocket"
	"github.com/stretchr/testify/require"
)

const wsPlugin = "com.example.fixture"
const wsTenant = "00000000-0000-4000-8000-000000000001"

type wsTestIssuer struct{}

func (wsTestIssuer) Issue(_ context.Context, in identity.IssueInput) (string, error) {
	if in.PluginID != wsPlugin || in.Claims.TenantUUID != wsTenant || in.Claims.MemberID != 202 ||
		(in.Transport != "ws_grant" && in.Transport != "ws_upgrade") {
		return "", fmt.Errorf("WS_TEST_IDENTITY")
	}
	return "fixture-" + in.Transport, nil
}

func TestFrameworkBrowserProtectedWS(t *testing.T) {
	gin.SetMode(gin.TestMode)
	auth.SetJWTSecret([]byte("fixture-secret"))
	engine := gin.New()
	host := httptest.NewUnstartedServer(engine)
	// The upstream sees its own Host header but the browser's public Origin.
	origin := "http://" + host.Listener.Addr().String()
	upgrader := websocket.Upgrader{CheckOrigin: func(r *http.Request) bool {
		return r.Header.Get("Origin") == origin
	}}
	var grants, upgrades, guarded atomic.Int32
	topics := []string{"fixture.session", "fixture.messages"}
	plugin := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		require.Empty(t, r.URL.Query().Get("authorization"))
		_, err := auth.ParseAndValidate(strings.TrimPrefix(r.Header.Get("Authorization"), "Bearer "), []byte("fixture-secret"), "powerx-auth", "plugin:"+wsPlugin)
		require.NoError(t, err)
		if r.Method == "POST" && r.URL.Path == "/api/v1/admin/runtime/ws-bus/grant" {
			require.Equal(t, "fixture-ws_grant", r.Header.Get(identity.Header))
			var body struct {
				Tenant string `json:"tenant_uuid"`
				Topics []string
			}
			require.NoError(t, json.NewDecoder(r.Body).Decode(&body))
			require.Equal(t, wsTenant, body.Tenant)
			require.Equal(t, topics, body.Topics)
			grants.Add(1)
			w.Header().Set("Content-Type", "application/json")
			require.NoError(t, json.NewEncoder(w).Encode(map[string]any{"data": map[string]any{
				"ok": true, "topics": topics, "expires_at": time.Now().Add(time.Minute),
			}}))
			return
		}
		require.Equal(t, "/api/v1/ws", r.URL.Path)
		require.Equal(t, "fixture-ws_upgrade", r.Header.Get(identity.Header))
		require.Equal(t, wsTenant, r.URL.Query().Get("tenant_uuid"))
		ws, err := upgrader.Upgrade(w, r, nil)
		require.NoError(t, err)
		defer ws.Close()
		require.NoError(t, ws.SetReadDeadline(time.Now().Add(10*time.Second)))
		var cmd struct {
			Type   string
			Topics []string
		}
		require.NoError(t, ws.ReadJSON(&cmd))
		require.Equal(t, "subscribe", cmd.Type)
		require.Equal(t, topics, cmd.Topics)
		n := upgrades.Add(1)
		require.Equal(t, n, grants.Load())
		for _, topic := range topics {
			require.NoError(t, ws.WriteJSON(gin.H{"type": "ack", "message": "subscribed", "payload": gin.H{"topics": []string{topic}}}))
			if topic == topics[0] && n == 2 {
				require.NoError(t, ws.WriteJSON(gin.H{"type": "event", "topic": topic, "payload": "partial"}))
			}
		}
		require.NoError(t, ws.WriteJSON(gin.H{"type": "event", "topic": topics[1], "payload": n}))
		if n == 1 {
			require.NoError(t, ws.WriteControl(websocket.CloseMessage, websocket.FormatCloseMessage(1012, "fixture"), time.Now().Add(time.Second)))
		} else {
			_, _, _ = ws.ReadMessage()
		}
	}))
	defer plugin.Close()
	target, err := url.Parse(plugin.URL)
	require.NoError(t, err)
	engine.GET("/", func(c *gin.Context) { c.Data(200, "text/html", []byte("<!doctype html>")) })
	dr := NewDynamicRouter("/_p", engine, func(c *gin.Context) {
		if c.GetHeader("Authorization") != "Bearer fixture" || c.Query("authorization") != "" {
			c.AbortWithStatus(401)
			return
		}
		claims := reqctx.CoreXClaims{TenantUUID: wsTenant, UserID: 101, MemberID: 202}
		ctx := reqctx.WithClaims(c.Request.Context(), &claims)
		ctx = reqctx.WithTenantUUID(ctx, claims.TenantUUID)
		ctx = reqctx.WithUserID(ctx, claims.UserID)
		ctx = reqctx.WithMemberID(ctx, claims.MemberID)
		c.Request = c.Request.WithContext(ctx)
		c.Set("auth_claims", claims)
		c.Next()
	})
	perm := Permission{Resource: "runtime.contract", Action: "tenant_context"}
	dr.BindAuthorizer(&registeredRouteAuthorizer{routes: map[string]Permission{"GET:/ws": perm, "POST:/admin/runtime/ws-bus/grant": perm}, perms: []string{"runtime.contract:tenant_context"}}, "powerx-auth", 0)
	dr.BindRequestIdentityIssuer(wsTestIssuer{})
	dr.BindTenantPluginGuard(func(_ context.Context, tenant, plugin string) error {
		if tenant != wsTenant || plugin != wsPlugin {
			return fmt.Errorf("WS_TEST_SCOPE")
		}
		guarded.Add(1)
		return nil
	})
	dr.MountAPIProxy(wsPlugin, target, "/api/v1", "/healthz")
	host.Start()
	defer host.Close()
	t.Logf("fixture pid=%d core=%s peer=%s", os.Getpid(), host.Listener.Addr(), plugin.Listener.Addr())
	ctx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	run := exec.CommandContext(ctx, "node", os.Getenv("PX_WS_BROWSER_SCRIPT"), "--browser", host.URL, os.Getenv("PX_WS_SDK"))
	output, err := run.CombinedOutput()
	t.Log(string(output))
	require.NoError(t, err)
	require.EqualValues(t, 2, grants.Load())
	require.EqualValues(t, 2, upgrades.Load())
	require.EqualValues(t, 4, guarded.Load())
}
