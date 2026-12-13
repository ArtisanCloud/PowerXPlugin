package main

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
	"github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/iam/delegated"
	fwmw "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/iam/middleware"
	"github.com/ArtisanCloud/PowerXPlugin/skeleton/backend/internal/config"
	dbx "github.com/ArtisanCloud/PowerXPlugin/skeleton/backend/internal/db"
	"github.com/ArtisanCloud/PowerXPlugin/skeleton/backend/internal/entity/models"
	dbtemplate "github.com/ArtisanCloud/PowerXPlugin/skeleton/backend/internal/entity/models/template"
	authx "github.com/ArtisanCloud/PowerXPlugin/skeleton/backend/internal/middleware"
	"github.com/ArtisanCloud/PowerXPlugin/skeleton/backend/internal/shared/app"
	"github.com/ArtisanCloud/PowerXPlugin/skeleton/backend/internal/transport/http/admin/templates"
	httpmw "github.com/ArtisanCloud/PowerXPlugin/skeleton/backend/internal/transport/http/middleware"
	"github.com/gin-gonic/gin"
	"github.com/google/uuid"
	"github.com/stretchr/testify/require"
	"gorm.io/gorm"
)

// Only the Core gateway and the authenticated inbound JWT are fixtures.
// The identity middleware, template handler and SQLite repository run together.
func TestRuntimeIdentityTemplateIsolation(t *testing.T) {
	defer models.ForceSchemaForTests(models.Schema())
	models.ForceSchemaForTests("")
	db, err := gorm.Open(dbx.SQLiteDialector("file:"+uuid.NewString()+"?mode=memory&cache=shared"), &gorm.Config{})
	require.NoError(t, err)
	sqlDB, err := db.DB()
	require.NoError(t, err)
	defer sqlDB.Close()
	require.NoError(t, db.AutoMigrate(&dbtemplate.Template{}))
	deps := &app.Deps{DB: db}
	handler := templates.NewTemplateHandler(deps)
	type account struct {
		tenant, user, member, ticket, record string
		denied                               atomic.Bool
	}
	newAccount := func(tag string) *account {
		a := &account{tenant: uuid.NewString(), user: uuid.NewString(), member: uuid.NewString(), ticket: "pxctx_v1_" + strings.Repeat(tag, 43)}
		record, err := handler.TemplateService.Create(authx.ContextWithTenantUUID(context.Background(), a.tenant), tag, tag, tag)
		require.NoError(t, err)
		a.record = record.UUID
		return a
	}
	a, b := newAccount("a"), newAccount("b")
	accounts := map[string]*account{a.ticket: a, b.ticket: b}
	var issued atomic.Int32
	var grants sync.Map
	core := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var in struct {
			Payload struct {
				Body struct {
					Operation string            `json:"operation"`
					Request   map[string]string `json:"request"`
					Token     string            `json:"access_token"`
				} `json:"body"`
			} `json:"payload"`
		}
		if r.URL.Path != "/custom/tenant/invocations" || r.Header.Get("Authorization") != "Bearer process" ||
			r.Header.Get("X-Tenant-UUID") != "" || r.URL.RawQuery != "" || json.NewDecoder(r.Body).Decode(&in) != nil {
			t.Error("RUNTIME_REQUEST_INVALID")
			w.WriteHeader(400)
			return
		}
		body := in.Payload.Body
		acct := accounts[body.Request["context_ticket"]]
		if acct == nil || len(body.Request) != 2 || body.Request["schema"] != contracts.IdentityQuerySchema {
			t.Error("TICKET_INVALID")
			w.WriteHeader(400)
			return
		}
		write := func(v any) {
			_ = json.NewEncoder(w).Encode(gin.H{"code": 200, "data": gin.H{"result": gin.H{"result": v}}})
		}
		if acct.denied.Load() {
			w.WriteHeader(403)
			code := "plugin_purchase_required"
			if acct == a {
				code = "plugin_entitlement_inactive"
			}
			_ = json.NewEncoder(w).Encode(gin.H{"error_code": code})
			return
		}
		now := time.Now().UTC()
		switch body.Operation {
		case "exchange_request_credential":
			token := fmt.Sprintf("pxic_v1_%043d", issued.Add(1))
			grants.Store(token, acct)
			write(gin.H{"schema": "powerx.iam.plugin-identity-credential/v1", "access_token": token, "expires_at": now.Add(20 * time.Second)})
		case "resolve_request_identity":
			if owner, ok := grants.LoadAndDelete(body.Token); !ok || owner != acct {
				t.Error("GRANT_TENANT_MISMATCH")
				w.WriteHeader(403)
				return
			}
			write(contracts.DelegatedIdentity{
				Schema: contracts.IdentityResultSchema, Mode: "delegated", PluginID: app.PluginID, TenantUUID: acct.tenant,
				UserUUID: acct.user, MemberUUID: &acct.member, Roles: []string{}, Permissions: []string{"templates:read"},
				PolicyVersion: "v1", PermsHash: "hash", SourceMethod: "GET", SourcePath: "/templates", Transport: "http",
				SourceRequestID: "request", SourceTraceID: "trace", TraceID: "resolved",
				ProofExpiresAt: now.Add(time.Minute), UserSessionExpiresAt: now.Add(time.Hour),
			})
		default:
			t.Error("OPERATION_INVALID")
			w.WriteHeader(400)
		}
	}))
	defer core.Close()
	client, err := newDelegatedIdentityClient(&config.GatewayConfig{BaseURL: core.URL, APIPrefix: "/custom", AuthScheme: "bearer"},
		delegated.TokenProviderFunc(func(context.Context) (string, error) { return "process", nil }))
	require.NoError(t, err)
	opts := httpmw.DelegatedIdentityOptions(deps, "/api/v1")
	opts.Resolver = client
	type businessIdentity struct{}
	router := gin.New()
	router.GET("/api/v1/templates", func(c *gin.Context) {
		authx.SetTenantContext(c, c.Request.Context().Value(businessIdentity{}).(authx.TenantContext))
	}, fwmw.RefreshDelegatedIdentity(opts), httpmw.EnsureTenant(), handler.GetTemplates)

	check := func(actor, proof *account, want int, code string) {
		t.Helper()
		ctx := context.WithValue(context.Background(), businessIdentity{}, authx.TenantContext{TenantUUID: actor.tenant, UserUUID: actor.user})
		r := httptest.NewRequestWithContext(ctx, "GET", "/api/v1/templates?tenant_uuid="+b.tenant, nil)
		r.Header.Set(contracts.IdentityContextHeader, proof.ticket)
		r.Header.Set("X-Tenant-UUID", a.tenant)
		w := httptest.NewRecorder()
		router.ServeHTTP(w, r)
		var out struct {
			Data  templates.TemplateListResponse `json:"data"`
			Error struct {
				Code string `json:"code"`
			} `json:"error"`
		}
		if w.Code != want || json.Unmarshal(w.Body.Bytes(), &out) != nil || out.Error.Code != code {
			t.Errorf("IDENTITY_STATUS_MISMATCH status=%d code=%s", w.Code, out.Error.Code)
			return
		}
		if want == 200 && (out.Data.Total != 1 || len(out.Data.List) != 1 || out.Data.List[0].UUID != actor.record) {
			t.Error("TEMPLATE_TENANT_MISMATCH")
		}
	}
	var wg sync.WaitGroup
	for _, actor := range []*account{a, b} {
		for n := 0; n < 8; n++ {
			wg.Add(1)
			go func() { defer wg.Done(); check(actor, actor, 200, "") }()
		}
	}
	wg.Wait()
	check(a, b, 403, "IAM_CONTEXT_TENANT_FORBIDDEN")
	b.denied.Store(true)
	check(b, b, 403, "plugin_purchase_required")
	check(a, a, 200, "")
	b.denied.Store(false)
	check(b, b, 200, "")
	a.denied.Store(true)
	check(a, a, 403, "plugin_entitlement_inactive")
	check(b, b, 200, "")
}
