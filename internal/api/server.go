// Package api exposes the ARNE node over REST /v1, JSON-RPC 2.0, and SSE.
package api

import (
	"bytes"
	"container/list"
	"crypto/rand"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"regexp"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/labstack/echo/v5"
	"github.com/labstack/echo/v5/middleware"
	"go.opentelemetry.io/otel/attribute"
	"go.opentelemetry.io/otel/codes"
	"go.opentelemetry.io/otel/propagation"
	oteltrace "go.opentelemetry.io/otel/trace"

	"github.com/anorebel/coin/internal/channel"
	"github.com/anorebel/coin/internal/compliance/access"
	"github.com/anorebel/coin/internal/idem"
	"github.com/anorebel/coin/internal/ledger"
	"github.com/anorebel/coin/internal/logging"
	"github.com/anorebel/coin/internal/metrics"
	"github.com/anorebel/coin/internal/node"
	"github.com/anorebel/coin/internal/protocol"
	"github.com/anorebel/coin/internal/shielded"
	"github.com/anorebel/coin/internal/smt"
	"github.com/anorebel/coin/internal/telemetry"
	"github.com/anorebel/coin/internal/workspace"
)

// Config configures the HTTP surface.
type Config struct {
	APIKeys        map[string][]string // key -> scopes ("read","write","admin")
	Workspace      *workspace.Workspace
	AuditGrants    *access.Registry // scoped auditor grants; nil disables scoping
	AllowedOrigins []string
	RateLimit      int         // requests per second per credential or IP; 0 disables
	OIDC           *OIDCConfig // RS256 JWT validation; nil disables
	AdminMTLS      bool        // a verified client certificate grants admin
	Devnet         bool
	Messages       *channel.Store      // channel message log; nil disables the message stream
	GroupDir       string              // channel group documents; empty keeps them in memory
	Metrics        *metrics.Registry   // Prometheus registry; nil disables /metrics
	PProf          bool                // expose /debug/pprof behind the admin scope
	Log            *logging.Logger     // structured request log; nil disables logging
	Tracing        *telemetry.Provider // request spans; nil records in-process
	Shared         *idem.Shared        // shared idempotency cache; nil keeps it in-process
	Validators     ValidatorSource     // consensus validator set; nil reports it as unavailable
}

// Server serves the node API.
type Server struct {
	node        *node.Node
	cfg         Config
	auth        *authenticator
	lim         *limiter
	submissions submissions
	writes      writeCache
	streams     streamSlots
	shared      *idem.Shared
	groups      *groupRegistry
}

// New builds an Echo server.
func New(n *node.Node, cfg Config) *echo.Echo {
	_, e := newServer(n, cfg)
	return e
}

func newServer(n *node.Node, cfg Config) (*Server, *echo.Echo) {
	if cfg.Tracing == nil {
		cfg.Tracing = telemetry.Default()
	}
	if cfg.Workspace != nil && cfg.AuditGrants == nil {
		cfg.AuditGrants = access.New("")
	}
	s := &Server{node: n, cfg: cfg, auth: newAuthenticator(cfg), shared: cfg.Shared, groups: newGroupRegistry(cfg.GroupDir)}
	if cfg.RateLimit > 0 {
		s.lim = newLimiter(cfg.RateLimit, cfg.RateLimit*2)
	}
	e := echo.New()
	e.HTTPErrorHandler = func(c *echo.Context, err error) {
		writeError(c, err)
	}
	// Compress everything except the event stream: an SSE response must reach
	// the client as it is written, and the pages are mostly CSS and JSON.
	e.Use(middleware.GzipWithConfig(middleware.GzipConfig{
		MinLength: 1024,
		Skipper: func(c *echo.Context) bool {
			return strings.HasPrefix(c.Request().URL.Path, "/v1/events")
		},
	}))
	e.Use(s.securityHeaders)
	if cfg.Log != nil {
		e.Use(s.logMiddleware)
	}
	if cfg.Metrics != nil {
		e.Use(s.metricsMiddleware)
	}
	e.Use(s.hostCheck)
	e.Use(s.authenticate)
	e.Use(s.limitMiddleware)
	e.Use(s.corsMiddleware)
	e.Use(s.originCheck)
	e.Use(func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			c.Set("started", time.Now())
			return next(c)
		}
	})

	e.GET("/explorer", s.explorer)
	e.GET("/explorer/theme.css", s.explorerCSS)
	e.GET("/explorer/app.css", s.explorerAppCSS)
	e.GET("/explorer/live.js", s.explorerLiveJS)
	e.GET("/wallet", s.walletPage)
	e.GET("/wallet/wallet.js", s.walletScript)
	e.GET("/wallet/bls.js", s.walletModule(walletBLS))
	e.GET("/wallet/memo.js", s.walletModule(walletMemo))
	e.GET("/wallet/mlkem.js", s.walletModule(walletMLKEM))
	e.GET("/wallet/shielded.js", s.walletModule(walletShielded))
	e.GET("/wallet/wordlist.txt", s.walletWordlist)
	e.GET("/workspace", s.workspacePage)
	e.GET("/workspace/channel.js", s.workspaceChannelScript)
	e.GET("/", func(c *echo.Context) error {
		return c.Redirect(http.StatusFound, "/explorer")
	})
	e.GET("/v1/openapi.json", s.openapi)
	if cfg.Metrics != nil {
		e.GET("/metrics", echo.WrapHandler(cfg.Metrics.Handler()))
	}
	if cfg.PProf {
		s.registerPProf(e)
	}
	e.GET("/v1/health", s.health)
	e.GET("/v1/version", s.version)
	e.GET("/v1/status", s.status)
	e.GET("/v1/assets", s.listAssets)
	e.GET("/v1/assets/:id", s.getAsset)
	e.GET("/v1/accounts/:address", s.getAccount)
	e.GET("/v1/accounts/:address/proof", s.accountProof)
	e.GET("/v1/accounts/:address/transactions", s.accountTxs)
	e.GET("/v1/supply/:asset", s.supply)
	e.GET("/v1/shielded/reserves", s.shieldedReserves)
	e.GET("/v1/shielded/notes", s.shieldedNotes)
	e.GET("/v1/shielded/notes/:commitment", s.shieldedNote)
	e.GET("/v1/shielded/circuits", s.shieldedCircuits)
	e.GET("/v1/shielded/circuits/:version", s.shieldedCircuit)
	e.GET("/v1/shielded/policy", s.shieldedPolicy)
	e.GET("/v1/escrows/:id", s.getEscrow, s.workspaceAction(workspace.ActionPaymentRead))
	e.GET("/v1/intents/:id", s.getIntent, s.workspaceAction(workspace.ActionPaymentRead))
	e.GET("/v1/transfers/:hash", s.getTransfer, s.workspaceAction(workspace.ActionPaymentRead))
	e.GET("/v1/subscriptions/:id", s.getSubscription, s.workspaceAction(workspace.ActionPaymentRead))
	e.GET("/v1/allowances/:owner/:spender/:asset", s.getAllowance)
	e.GET("/v1/blocks", s.listBlocks)
	e.GET("/v1/blocks/:height", s.getBlock)
	e.GET("/v1/transactions/:hash", s.getTx)
	e.GET("/v1/transactions/:hash/status", deprecatedHandler(s.getTx, "Tue, 04 May 2027 00:00:00 GMT", "/v1/transactions/{hash}"))
	e.GET("/v1/events", s.events)
	e.GET("/v1/webhooks/key", s.webhookKey)
	e.GET("/v1/proofs/*", s.keyProof)
	e.GET("/v1/channels/:channel/messages", s.listMessages, s.workspaceAction(workspace.ActionChannelRead))
	e.GET("/v1/channels/:channel/group", s.getChannelGroup, s.workspaceAction(workspace.ActionChannelRead))
	e.GET("/v1/governance/params", s.governanceParams)
	e.GET("/v1/governance/proposals", s.listProposals)
	e.GET("/v1/governance/proposals/:id", s.getProposal)
	e.GET("/v1/validators", s.listValidators)
	e.GET("/v1/staking/accounts/:address", s.getStake)

	e.POST("/v1/transactions", s.submitTx, s.require("write"), s.workspaceAction(workspace.ActionPaymentWrite))
	e.POST("/v1/transactions/simulate", s.simulateTx, s.require("write"), s.workspaceAction(workspace.ActionPaymentRead))
	e.POST("/v1/shielded/threshold/verify", s.verifyThreshold)
	e.POST("/v1/blocks/produce", s.produceBlock, s.require("admin"), s.idempotent)
	e.POST("/v1/faucet", s.faucet, s.require("write"), s.idempotent)
	e.POST("/v1/channels/:channel/messages", s.publishMessage, s.require("write"), s.workspaceAction(workspace.ActionChannelWrite), s.idempotent)
	e.POST("/v1/channels/:channel/group", s.createChannelGroup, s.require("write"), s.workspaceAction(workspace.ActionChannelWrite))
	e.POST("/v1/channels/:channel/group/commits", s.commitChannelGroup, s.require("write"), s.workspaceAction(workspace.ActionChannelWrite))
	e.PUT("/v1/admin/log-level", s.setLogLevel, s.require("admin"))
	e.GET("/v1/workspace", s.getWorkspace)
	e.GET("/v1/workspace/members", s.listWorkspaceMembers, s.workspaceAction(workspace.ActionMemberRead))
	e.PUT("/v1/workspace/members/:id", s.setWorkspaceMember, s.workspaceAction(workspace.ActionMemberManage), s.idempotent)
	e.DELETE("/v1/workspace/members/:id", s.deleteWorkspaceMember, s.workspaceAction(workspace.ActionMemberManage), s.idempotent)
	e.GET("/v1/workspace/audit", s.getWorkspaceAudit, s.workspaceAction(workspace.ActionAuditRead))
	e.GET("/v1/audit/grants", s.listGrants, s.workspaceAction(workspace.ActionAuditRead))
	e.POST("/v1/audit/grants", s.createGrant, s.workspaceAction(workspace.ActionSettings), s.idempotent)
	e.DELETE("/v1/audit/grants/:id", s.revokeGrant, s.workspaceAction(workspace.ActionSettings), s.idempotent)
	e.GET("/v1/audit/grants/log", s.getGrantLog, s.workspaceAction(workspace.ActionSettings))
	e.POST("/rpc", s.rpc)
	return s, e
}

// cspNonceKey holds the per-response nonce the HTML pages put on their one
// inline module script. It is generated for every request so a page cannot
// reuse another response's nonce.
const cspNonceKey = "csp-nonce"

func (s *Server) securityHeaders(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		w := c.Response()
		w.Header().Set("X-Content-Type-Options", "nosniff")
		w.Header().Set("X-Frame-Options", "DENY")
		w.Header().Set("Referrer-Policy", "no-referrer")
		var buf [16]byte
		if _, err := rand.Read(buf[:]); err != nil {
			return err
		}
		nonce := base64.RawURLEncoding.EncodeToString(buf[:])
		c.Set(cspNonceKey, nonce)
		// The pages are one HTML document plus same-origin CSS and modules, so
		// nothing but the nonce'd inline module needs to run. Inline style is
		// not needed either: every page style lives in app.css or theme.css.
		w.Header().Set("Content-Security-Policy", strings.Join([]string{
			"default-src 'self'",
			"script-src 'self' 'nonce-" + nonce + "'",
			"style-src 'self'",
			"img-src 'self' data:",
			"connect-src 'self'",
			"font-src 'self'",
			"object-src 'none'",
			"base-uri 'none'",
			"form-action 'self'",
			"frame-ancestors 'none'",
		}, "; "))
		return next(c)
	}
}

// page serves an embedded HTML page, stamping the request's CSP nonce onto the
// script tag placeholder so the inline module is allowed and nothing else is.
func (s *Server) page(c *echo.Context, html []byte) error {
	nonce, _ := c.Get(cspNonceKey).(string)
	c.Response().Header().Set("Cache-Control", "no-store")
	return c.Blob(http.StatusOK, "text/html; charset=utf-8",
		[]byte(strings.ReplaceAll(string(html), "{{nonce}}", nonce)))
}

// hostCheck stops a website from pointing its own name at a node on this
// computer: the browser would treat the node as part of that site, so neither
// CORS nor originCheck would apply. Only a node without credentials is at risk,
// because the site cannot know a key.
func (s *Server) hostCheck(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		request := c.Request()
		if !s.auth.enabled() && (s.cfg.Devnet || overLoopback(request)) && !s.localHost(request.Host) {
			return &apiError{status: http.StatusForbidden, code: "HOST_REJECTED",
				msg: "open this node by its IP address or localhost, or list its public address in --allow-origin"}
		}
		return next(c)
	}
}

func overLoopback(request *http.Request) bool {
	addr, ok := request.Context().Value(http.LocalAddrContextKey).(*net.TCPAddr)
	return ok && addr.IP.IsLoopback()
}

// localHost reports whether a Host header is one that no website on the internet
// can own: an IP address, a name without dots such as a container's, or a suffix
// that is not public. The hosts in AllowedOrigins count as well.
func (s *Server) localHost(host string) bool {
	name := strings.TrimSuffix(strings.ToLower((&url.URL{Host: host}).Hostname()), ".")
	if !strings.Contains(name, ".") || net.ParseIP(name) != nil {
		return true
	}
	for _, suffix := range []string{".localhost", ".local", ".internal", ".svc"} {
		if strings.HasSuffix(name, suffix) {
			return true
		}
	}
	for _, allowed := range s.cfg.AllowedOrigins {
		if origin, err := url.Parse(allowed); err == nil && strings.EqualFold(origin.Hostname(), name) {
			return true
		}
	}
	return false
}

// originCheck refuses a state-changing request that a browser sent from another
// origin. The API has no cookies to ride on, but a page on another origin must
// not be able to make a browser sign a request with a key it cannot read. A
// client with no Origin header (a CLI, a server integration) is unaffected.
func (s *Server) originCheck(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		request := c.Request()
		if request.Method != http.MethodGet && request.Method != http.MethodHead && request.Method != http.MethodOptions {
			origin := request.Header.Get("Origin")
			if origin != "" && !s.allowedOrigin(request, origin) {
				return &apiError{status: http.StatusForbidden, code: "ORIGIN_REJECTED",
					msg: "the request came from an origin this node does not accept"}
			}
		}
		return next(c)
	}
}

func (s *Server) allowedOrigin(request *http.Request, origin string) bool {
	for _, allowed := range s.cfg.AllowedOrigins {
		if allowed == origin {
			return true
		}
	}
	scheme := "http"
	if request.TLS != nil {
		scheme = "https"
	}
	if proto := request.Header.Get("X-Forwarded-Proto"); proto == "http" || proto == "https" {
		scheme = proto
	}
	return origin == scheme+"://"+request.Host
}

func (s *Server) corsMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		origin := c.Request().Header.Get("Origin")
		if origin != "" {
			for _, allowed := range s.cfg.AllowedOrigins {
				if allowed == origin {
					w := c.Response()
					w.Header().Set("Access-Control-Allow-Origin", origin)
					w.Header().Set("Vary", "Origin")
					w.Header().Set("Access-Control-Allow-Methods", "GET, POST, OPTIONS")
					w.Header().Set("Access-Control-Allow-Headers", "Authorization, Content-Type, Idempotency-Key, X-Request-ID, traceparent")
					w.Header().Set("Access-Control-Expose-Headers", "X-Request-ID, traceparent")
					break
				}
			}
		}
		if c.Request().Method == http.MethodOptions {
			return c.NoContent(http.StatusNoContent)
		}
		return next(c)
	}
}

// logMiddleware correlates one request with its response log record. Only the
// matched route is logged, never the raw path or query string.
func (s *Server) logMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		start := time.Now()
		id := requestID(c.Request().Header.Get("X-Request-ID"))
		c.Response().Header().Set("X-Request-ID", id)
		// Continue an inbound trace or start one. The response carries the
		// server span so a caller can correlate without reading logs.
		route := routePath(c)
		ctx := s.cfg.Tracing.Propagator().Extract(
			c.Request().Context(), propagation.HeaderCarrier(c.Request().Header))
		ctx, span := s.cfg.Tracing.Tracer("arne/api").Start(ctx,
			c.Request().Method+" "+route, oteltrace.WithSpanKind(oteltrace.SpanKindServer))
		c.SetRequest(c.Request().WithContext(ctx))
		sc := span.SpanContext()
		if tp := traceparent(sc); tp != "" {
			c.Response().Header().Set("traceparent", tp)
		}
		err := next(c)
		status := requestStatus(c, err)
		span.SetAttributes(
			attribute.String("http.request.method", c.Request().Method),
			attribute.String("http.route", route),
			attribute.Int("http.response.status_code", status),
		)
		if err != nil {
			span.RecordError(err)
			span.SetStatus(codes.Error, err.Error())
		}
		span.End()
		s.cfg.Log.Info("api_request",
			"component", "api",
			"request_id", id,
			"trace_id", sc.TraceID().String(),
			"span_id", sc.SpanID().String(),
			"method", c.Request().Method,
			"route", route,
			"status", status,
			"duration_ms", time.Since(start).Milliseconds(),
		)
		return err
	}
}

// traceparent renders a span context as a version 00 traceparent value.
func traceparent(sc oteltrace.SpanContext) string {
	if !sc.IsValid() {
		return ""
	}
	return fmt.Sprintf("00-%s-%s-%02x", sc.TraceID(), sc.SpanID(), byte(sc.TraceFlags()))
}

// requestID keeps a well-formed client ID or generates a new one.
func requestID(raw string) string {
	if len(raw) >= 1 && len(raw) <= 64 {
		valid := true
		for _, r := range raw {
			if !(r >= 'a' && r <= 'z' || r >= 'A' && r <= 'Z' || r >= '0' && r <= '9' ||
				r == '.' || r == '_' || r == '-') {
				valid = false
				break
			}
		}
		if valid {
			return raw
		}
	}
	var buf [16]byte
	if _, err := rand.Read(buf[:]); err != nil {
		return strconv.FormatInt(time.Now().UnixNano(), 16)
	}
	return hex.EncodeToString(buf[:])
}

func routePath(c *echo.Context) string {
	if path := c.Path(); path != "" {
		return path
	}
	return "unmatched"
}

// requestStatus resolves the status a handler produced or returned as an error.
func requestStatus(c *echo.Context, err error) int {
	status := 0
	if res, ok := c.Response().(*echo.Response); ok {
		status = res.Status
	}
	var ae *apiError
	var le *ledger.Error
	switch {
	case errors.As(err, &ae):
		return ae.status
	case errors.As(err, &le):
		return statusFor(le.Code)
	case err != nil:
		if code := echo.StatusCode(err); code != 0 {
			return code
		}
		return http.StatusInternalServerError
	case status == 0:
		return http.StatusOK
	}
	return status
}

func (s *Server) setLogLevel(c *echo.Context) error {
	body, err := readBody(c)
	if err != nil {
		return err
	}
	var in struct {
		Level string `json:"level"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "body must be {\"level\":\"debug|info|warn|error\"}")
	}
	if err := s.cfg.Log.SetLevel(in.Level); err != nil {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
	}
	return c.JSON(http.StatusOK, map[string]string{"level": s.cfg.Log.Level()})
}

// metricsMiddleware records the outcome of every request. Status comes from
// the returned error when the handler has not written a response yet.
func (s *Server) metricsMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		start := time.Now()
		err := next(c)
		s.cfg.Metrics.ObserveRequest(c.Request().Method, routePath(c), requestStatus(c, err), time.Since(start))
		return err
	}
}

func (s *Server) limitMiddleware(next echo.HandlerFunc) echo.HandlerFunc {
	return func(c *echo.Context) error {
		if s.lim != nil && !s.lim.allow(rateKey(c)) {
			return apiErr(http.StatusTooManyRequests, "RATE_LIMITED", "too many requests")
		}
		return next(c)
	}
}

func (s *Server) checkScope(c *echo.Context, scope string) error {
	if !s.auth.enabled() {
		if scope == "admin" && !s.cfg.Devnet {
			return apiErr(http.StatusUnauthorized, "AUTH_REQUIRED", "authentication required for admin routes")
		}
		return nil
	}
	cred := credentialFrom(c)
	if scope == "admin" && cred != nil && cred.MTLSAdmin {
		return nil
	}
	if cred == nil {
		return apiErr(http.StatusUnauthorized, "UNAUTHORIZED", "authentication required")
	}
	if !cred.hasScope(scope) {
		return apiErr(http.StatusForbidden, "FORBIDDEN", "missing scope "+scope)
	}
	return nil
}

func (s *Server) require(scope string) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			if err := s.checkScope(c, scope); err != nil {
				return err
			}
			return next(c)
		}
	}
}

func (s *Server) checkWorkspace(c *echo.Context, action workspace.Action, target string) (string, error) {
	if s.cfg.Workspace == nil {
		return "", nil
	}
	actor, err := s.principal(c)
	if err != nil {
		return "", err
	}
	if err := s.cfg.Workspace.Require(actor, action, target); err != nil {
		return "", apiErr(http.StatusForbidden, "FORBIDDEN", "role cannot "+string(action))
	}
	c.Set("actor", actor)
	return actor, nil
}

// workspaceAction enforces a workspace permission when a workspace is loaded.
// Unknown API keys are rejected; the resolved member ID is stored as "actor".
func (s *Server) workspaceAction(action workspace.Action) echo.MiddlewareFunc {
	return func(next echo.HandlerFunc) echo.HandlerFunc {
		return func(c *echo.Context) error {
			if _, err := s.checkWorkspace(c, action, auditTarget(c)); err != nil {
				return err
			}
			return next(c)
		}
	}
}

func auditTarget(c *echo.Context) string {
	if id := c.Param("id"); id != "" {
		return id
	}
	return c.Path()
}

func (s *Server) principal(c *echo.Context) (string, error) {
	if s.cfg.Workspace == nil {
		return "", apiErr(http.StatusNotFound, "NOT_FOUND", "workspace is not configured")
	}
	key := strings.TrimPrefix(c.Request().Header.Get("Authorization"), "Bearer ")
	if actor, ok := s.cfg.Workspace.Actor(key); ok {
		return actor, nil
	}
	if cred := credentialFrom(c); cred != nil && cred.Subject != "" {
		if _, ok := s.cfg.Workspace.RoleOf(cred.Subject); ok {
			return cred.Subject, nil
		}
	}
	return "", apiErr(http.StatusUnauthorized, "UNAUTHORIZED", "missing or invalid API key")
}

func (s *Server) getWorkspace(c *echo.Context) error {
	actor, err := s.principal(c)
	if err != nil {
		return err
	}
	role, _ := s.cfg.Workspace.RoleOf(actor)
	return c.JSON(http.StatusOK, map[string]any{
		"actor": actor, "role": role, "permissions": workspace.Permissions(role),
	})
}

func (s *Server) listWorkspaceMembers(c *echo.Context) error {
	return c.JSON(http.StatusOK, map[string]any{"items": s.cfg.Workspace.Members()})
}

func (s *Server) setWorkspaceMember(c *echo.Context) error {
	body, err := readBody(c)
	if err != nil {
		return err
	}
	var in struct {
		Role workspace.Role `json:"role"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "body must be {\"role\":\"...\"}")
	}
	actor, _ := c.Get("actor").(string)
	id := c.Param("id")
	if err := s.cfg.Workspace.SetRole(actor, id, in.Role); err != nil {
		// A refused change is still an attempt worth keeping in the log.
		_ = s.cfg.Workspace.Audit(actor, workspace.ActionMemberManage, id, "denied", err.Error())
		return workspaceError(err)
	}
	return c.JSON(http.StatusOK, map[string]any{"id": id, "role": in.Role})
}

func (s *Server) deleteWorkspaceMember(c *echo.Context) error {
	actor, _ := c.Get("actor").(string)
	if err := s.cfg.Workspace.Remove(actor, c.Param("id")); err != nil {
		_ = s.cfg.Workspace.Audit(actor, workspace.ActionMemberManage, c.Param("id"), "denied", err.Error())
		return workspaceError(err)
	}
	return c.NoContent(http.StatusNoContent)
}

func (s *Server) getWorkspaceAudit(c *echo.Context) error {
	var after uint64
	if raw := c.QueryParam("after"); raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "after must be a sequence number")
		}
		after = v
	}
	limit := 100
	if raw := c.QueryParam("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "limit must be positive")
		}
		limit = v
	}
	return c.JSON(http.StatusOK, map[string]any{"items": s.cfg.Workspace.Entries(after, limit)})
}

func workspaceError(err error) error {
	switch {
	case errors.Is(err, workspace.ErrForbidden), errors.Is(err, workspace.ErrUnknownActor):
		return apiErr(http.StatusForbidden, "FORBIDDEN", err.Error())
	case errors.Is(err, workspace.ErrUnknownMember):
		return apiErr(http.StatusNotFound, "NOT_FOUND", err.Error())
	case errors.Is(err, workspace.ErrLastOwner):
		return apiErr(http.StatusConflict, "LAST_OWNER", err.Error())
	case errors.Is(err, workspace.ErrInvalid):
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
	default:
		return err
	}
}

// auditScope restricts auditors to grants covering the record's asset. Owners,
// admins, and members are not scoped here.
func (s *Server) auditScope(c *echo.Context, asset string) error {
	if s.cfg.Workspace == nil || s.cfg.AuditGrants == nil {
		return nil
	}
	actor, ok := c.Get("actor").(string)
	if !ok {
		return nil
	}
	role, _ := s.cfg.Workspace.RoleOf(actor)
	if role != workspace.RoleAuditor {
		return nil
	}
	if _, err := s.cfg.AuditGrants.Check(actor, asset, time.Now().Unix()); err != nil {
		return apiErr(http.StatusForbidden, "AUDIT_SCOPE", err.Error())
	}
	return nil
}

func (s *Server) grants(c *echo.Context) (*access.Registry, error) {
	if s.cfg.AuditGrants == nil || s.cfg.Workspace == nil {
		return nil, apiErr(http.StatusNotFound, "NOT_FOUND", "audit grants are not configured")
	}
	return s.cfg.AuditGrants, nil
}

func (s *Server) listGrants(c *echo.Context) error {
	r, err := s.grants(c)
	if err != nil {
		return err
	}
	actor, _ := c.Get("actor").(string)
	role, _ := s.cfg.Workspace.RoleOf(actor)
	if role == workspace.RoleAuditor {
		return c.JSON(http.StatusOK, map[string]any{"items": r.List(actor)})
	}
	return c.JSON(http.StatusOK, map[string]any{"items": r.List("")})
}

func (s *Server) createGrant(c *echo.Context) error {
	r, err := s.grants(c)
	if err != nil {
		return err
	}
	body, err := readBody(c)
	if err != nil {
		return err
	}
	var in struct {
		Auditor string   `json:"auditor"`
		Assets  []string `json:"assets"`
		From    int64    `json:"from"`
		Until   int64    `json:"until"`
		Purpose string   `json:"purpose"`
	}
	if err := json.Unmarshal(body, &in); err != nil {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "body must be {auditor, assets, from, until, purpose}")
	}
	g, err := r.Grant(access.Grant{
		Auditor: in.Auditor, Assets: in.Assets, From: in.From, Until: in.Until, Purpose: in.Purpose,
	})
	if err != nil {
		if errors.Is(err, access.ErrExists) {
			return apiErr(http.StatusConflict, "GRANT_EXISTS", err.Error())
		}
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", err.Error())
	}
	return c.JSON(http.StatusCreated, g)
}

func (s *Server) revokeGrant(c *echo.Context) error {
	r, err := s.grants(c)
	if err != nil {
		return err
	}
	if err := r.Revoke(c.Param("id")); err != nil {
		if errors.Is(err, access.ErrUnknown) {
			return apiErr(http.StatusNotFound, "NOT_FOUND", "grant not found")
		}
		return err
	}
	return c.NoContent(http.StatusNoContent)
}

func (s *Server) getGrantLog(c *echo.Context) error {
	r, err := s.grants(c)
	if err != nil {
		return err
	}
	var after uint64
	if raw := c.QueryParam("after"); raw != "" {
		v, err := strconv.ParseUint(raw, 10, 64)
		if err != nil {
			return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "after must be a sequence number")
		}
		after = v
	}
	limit := 100
	if raw := c.QueryParam("limit"); raw != "" {
		v, err := strconv.Atoi(raw)
		if err != nil || v <= 0 {
			return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "limit must be positive")
		}
		limit = v
	}
	return c.JSON(http.StatusOK, map[string]any{"items": r.Events(after, limit)})
}

// --- read handlers ---

func (s *Server) health(c *echo.Context) error {
	st := s.node.Status()
	status := http.StatusOK
	if st.Halted != "" {
		status = http.StatusServiceUnavailable
	}
	return c.JSON(status, map[string]any{"status": map[bool]string{true: "halted", false: "ok"}[st.Halted != ""], "height": st.Height})
}

func (s *Server) version(c *echo.Context) error {
	return c.JSON(http.StatusOK, map[string]any{
		"protocol": protocol.ProtocolVersion, "tx_version": protocol.CurrentTxVersion, "api": "v1",
		"cbor": "deterministic", "state": "smt-sha256",
	})
}

func (s *Server) status(c *echo.Context) error {
	return c.JSON(http.StatusOK, s.node.Status())
}

func (s *Server) listAssets(c *echo.Context) error {
	if err := checkQuery(c, "limit", "cursor", "order", "class", "issuer"); err != nil {
		return err
	}
	limit, err := pageLimit(c, 100, 1000)
	if err != nil {
		return err
	}
	cursor, err := assetCursor(c)
	if err != nil {
		return err
	}
	descending, err := pageOrder(c)
	if err != nil {
		return err
	}
	class, issuer := c.QueryParam("class"), c.QueryParam("issuer")
	type assetEntry struct {
		a              protocol.Asset
		supply, burned uint64
	}
	entries := make([]assetEntry, 0, limit)
	next := ""
	if err := s.node.View(func(st *ledger.State) error {
		ids := st.Assets()
		if descending {
			for i, j := 0, len(ids)-1; i < j; i, j = i+1, j-1 {
				ids[i], ids[j] = ids[j], ids[i]
			}
		}
		for _, id := range ids {
			if cursor != "" {
				if descending && id >= cursor || !descending && id <= cursor {
					continue
				}
			}
			a, _, err := st.Asset(id)
			if err != nil {
				return err
			}
			if class != "" && a.Class != class || issuer != "" && a.Issuer != issuer {
				continue
			}
			if len(entries) == limit {
				next = entries[len(entries)-1].a.ID
				break
			}
			entries = append(entries, assetEntry{a: a, supply: st.Supply(id), burned: st.Burned(id)})
		}
		return nil
	}); err != nil {
		return err
	}
	out := make([]map[string]any, 0, len(entries))
	for _, e := range entries {
		out = append(out, assetView(e.a, e.supply, e.burned))
	}
	body := map[string]any{"items": out}
	if next != "" {
		body["next_cursor"] = next
	}
	return c.JSON(http.StatusOK, body)
}

func assetView(a any, supply, burned uint64) map[string]any {
	b, _ := json.Marshal(a)
	var m map[string]any
	_ = json.Unmarshal(b, &m)
	m["supply"] = supply
	m["burned"] = burned
	return m
}

func (s *Server) getAsset(c *echo.Context) error {
	id := c.Param("id")
	var asset protocol.Asset
	var supply, burned uint64
	var ok bool
	if err := s.node.View(func(st *ledger.State) error {
		var err error
		asset, ok, err = st.Asset(id)
		if err != nil {
			return err
		}
		if ok {
			supply, burned = st.Supply(id), st.Burned(id)
		}
		return nil
	}); err != nil {
		return err
	}
	if !ok {
		return apiErr(http.StatusNotFound, "UNKNOWN_ASSET", "asset not found")
	}
	return c.JSON(http.StatusOK, assetView(asset, supply, burned))
}

func (s *Server) getAccount(c *echo.Context) error {
	addr := c.Param("address")
	var info ledger.AccountInfo
	var created bool
	if err := s.node.View(func(st *ledger.State) error {
		info, created = st.Account(addr)
		return nil
	}); err != nil {
		return err
	}
	if !created {
		return c.JSON(http.StatusOK, map[string]any{"address": addr, "exists": false, "balances": map[string]uint64{}, "nonce": 0})
	}
	return c.JSON(http.StatusOK, map[string]any{
		"address": info.Address, "exists": true, "nonce": info.Nonce,
		"auth": info.Auth, "balances": info.Balances,
	})
}

var txCursorPattern = regexp.MustCompile(`^(0|[1-9][0-9]*)-(0|[1-9][0-9]*)$`)

// accountTxs lists the retained transactions an account signed or that name
// it, newest first. The cursor is the <height>-<index> of the last entry
// already returned.
func (s *Server) accountTxs(c *echo.Context) error {
	if err := checkQuery(c, "limit", "cursor"); err != nil {
		return err
	}
	addr := c.Param("address")
	if _, _, err := protocol.DecodeAddress(addr); err != nil {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "address is not a valid account address")
	}
	limit, err := pageLimit(c, 50, 200)
	if err != nil {
		return err
	}
	var cursor *node.TxRef
	if raw := c.QueryParam("cursor"); raw != "" {
		m := txCursorPattern.FindStringSubmatch(raw)
		if m == nil {
			return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "cursor must be <height>-<index>")
		}
		height, err1 := strconv.ParseUint(m[1], 10, 64)
		index, err2 := strconv.Atoi(m[2])
		if err1 != nil || err2 != nil {
			return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "cursor must be <height>-<index>")
		}
		cursor = &node.TxRef{Height: height, Index: index}
	}
	items, next := s.node.AccountTxs(addr, limit, cursor)
	body := map[string]any{"items": items}
	if next != nil {
		body["next_cursor"] = fmt.Sprintf("%d-%d", next.Height, next.Index)
	}
	return c.JSON(http.StatusOK, body)
}

func (s *Server) accountProof(c *echo.Context) error {
	addr := c.Param("address")
	asset := c.QueryParam("asset")
	key := "account/" + addr + "/nonce"
	if asset != "" {
		key = "balance/" + addr + "/" + asset
	}
	p, err := s.node.Proof(key)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, proofView(p))
}

func (s *Server) keyProof(c *echo.Context) error {
	key := c.Param("*")
	p, err := s.node.Proof(key)
	if err != nil {
		return err
	}
	return c.JSON(http.StatusOK, proofView(p))
}

func proofView(p smt.Proof) map[string]any {
	siblings := make([]string, len(p.Siblings))
	for i, sib := range p.Siblings {
		siblings[i] = hex.EncodeToString(sib[:])
	}
	value := ""
	if p.Value != nil {
		value = hex.EncodeToString(p.Value)
	}
	out := map[string]any{
		"key": p.Key, "value": value, "included": p.Value != nil,
		"depth": p.Depth, "terminal": hex.EncodeToString(p.Terminal[:]),
		"siblings": siblings,
	}
	if p.Value == nil && p.Terminal != smt.Empty {
		out["leaf_path"] = hex.EncodeToString(p.LeafPath[:])
		out["leaf_value"] = hex.EncodeToString(p.LeafValue[:])
	}
	return out
}

func (s *Server) supply(c *echo.Context) error {
	id := c.Param("asset")
	var exists bool
	var supply, burned uint64
	if err := s.node.View(func(st *ledger.State) error {
		_, ok, err := st.Asset(id)
		if err != nil {
			return err
		}
		exists = ok
		if ok {
			supply, burned = st.Supply(id), st.Burned(id)
		}
		return nil
	}); err != nil {
		return err
	}
	if !exists {
		return apiErr(http.StatusNotFound, "UNKNOWN_ASSET", "asset not found")
	}
	return c.JSON(http.StatusOK, map[string]any{"asset": id, "supply": supply, "burned": burned})
}

func (s *Server) shieldedReserves(c *echo.Context) error {
	var reserves []ledger.ShieldedReserve
	if err := s.node.View(func(st *ledger.State) error {
		reserves = st.ShieldedReserves()
		return nil
	}); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"reserves": reserves})
}

func (s *Server) shieldedNotes(c *echo.Context) error {
	if err := checkQuery(c, "owner", "after", "limit"); err != nil {
		return err
	}
	rawOwner, err := hex.DecodeString(c.QueryParam("owner"))
	if err != nil {
		return apiErr(http.StatusBadRequest, "INVALID_PAYLOAD", "owner must be hex")
	}
	owner, err := shielded.ParsePoint(rawOwner)
	if err != nil {
		return apiErr(http.StatusBadRequest, "INVALID_PAYLOAD", "owner must be a 48-byte point")
	}
	limit, err := pageLimit(c, 100, 1000)
	if err != nil {
		return err
	}
	after := c.QueryParam("after")
	if after != "" {
		rawAfter, err := hex.DecodeString(after)
		if err != nil {
			return apiErr(http.StatusBadRequest, "INVALID_PAYLOAD", "after must be hex")
		}
		if _, err := shielded.ParsePoint(rawAfter); err != nil {
			return apiErr(http.StatusBadRequest, "INVALID_PAYLOAD", "after must be a commitment")
		}
	}
	var notes []ledger.ShieldedNote
	var cursor string
	if err := s.node.View(func(st *ledger.State) error {
		notes, cursor = st.ShieldedNotes(owner, after, limit)
		return nil
	}); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{"notes": notes, "next_cursor": cursor})
}

func (s *Server) shieldedCircuits(c *echo.Context) error {
	if err := checkQuery(c, "height"); err != nil {
		return err
	}
	raw := c.QueryParam("height")
	var height int64
	if raw != "" {
		parsed, err := strconv.ParseInt(raw, 10, 64)
		if err != nil || parsed < 0 {
			return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "height must be a non-negative integer")
		}
		height = parsed
	}
	var one shielded.Circuit
	var list []shielded.Circuit
	var found bool
	if err := s.node.View(func(st *ledger.State) error {
		pool := st.ShieldedPool()
		if raw != "" {
			one, found = pool.CircuitAt(height)
			return nil
		}
		list = pool.Circuits()
		return nil
	}); err != nil {
		return err
	}
	if raw != "" {
		if !found {
			return apiErr(http.StatusNotFound, "UNKNOWN_CIRCUIT", "no circuit active at that height")
		}
		return c.JSON(http.StatusOK, map[string]any{"circuit": one})
	}
	return c.JSON(http.StatusOK, map[string]any{"circuits": list})
}

func (s *Server) shieldedCircuit(c *echo.Context) error {
	version, err := strconv.ParseUint(c.Param("version"), 10, 64)
	if err != nil || version == 0 {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "version must be a positive integer")
	}
	var circuit shielded.Circuit
	var ok bool
	if err := s.node.View(func(st *ledger.State) error {
		circuit, ok = st.ShieldedPool().Circuit(version)
		return nil
	}); err != nil {
		return err
	}
	if !ok {
		return apiErr(http.StatusNotFound, "UNKNOWN_CIRCUIT", "circuit not found")
	}
	return c.JSON(http.StatusOK, map[string]any{"circuit": circuit})
}

func (s *Server) shieldedPolicy(c *echo.Context) error {
	var doc []byte
	var ok bool
	var active any
	var policyErr error
	if err := s.node.View(func(st *ledger.State) error {
		doc, ok = st.ShieldedPolicyDocument()
		if !ok {
			return nil
		}
		doc = append([]byte(nil), doc...)
		ps, err := st.ShieldedPolicy()
		if err != nil {
			policyErr = err
			return nil
		}
		if v, ok := ps.At(st.Height()); ok {
			active = v.Version
		}
		return nil
	}); err != nil {
		return err
	}
	if policyErr != nil {
		return apiErr(http.StatusInternalServerError, "INVARIANT_VIOLATION", policyErr.Error())
	}
	if !ok {
		return c.JSON(http.StatusOK, map[string]any{"policy": nil})
	}
	return c.JSON(http.StatusOK, map[string]any{
		"policy": json.RawMessage(doc), "active": active,
	})
}

func (s *Server) shieldedNote(c *echo.Context) error {
	raw, err := hex.DecodeString(c.Param("commitment"))
	if err != nil {
		return apiErr(http.StatusBadRequest, "INVALID_PAYLOAD", "commitment must be hex")
	}
	cm, err := shielded.ParsePoint(raw)
	if err != nil {
		return apiErr(http.StatusBadRequest, "INVALID_PAYLOAD", "invalid commitment")
	}
	var rec shielded.Record
	var ok, spent bool
	if err := s.node.View(func(st *ledger.State) error {
		pool := st.ShieldedPool()
		rec, ok = pool.Note(cm)
		if !ok {
			return nil
		}
		spent = pool.SpentNote(cm)
		return nil
	}); err != nil {
		return err
	}
	if !ok {
		return apiErr(http.StatusNotFound, "UNKNOWN_NOTE", "note not found")
	}
	nullifierBase := shielded.NullifierBase(cm).String()
	return c.JSON(http.StatusOK, map[string]any{
		"commitment": cm.String(), "asset": rec.Asset, "owner": rec.Owner.String(),
		"cv": rec.CV.String(), "d": hex.EncodeToString(rec.D), "enc": hex.EncodeToString(rec.Enc),
		"spent": spent, "nullifier_base": nullifierBase,
	})
}

// verifyThreshold checks a threshold proof against what the chain holds for
// the notes: each value commitment and the owner key. An auditor never has to
// trust values the prover supplies. It reads state and changes nothing.
func (s *Server) verifyThreshold(c *echo.Context) error {
	body, err := readBody(c)
	if err != nil {
		return err
	}
	var req struct {
		Commitments []string `json:"commitments"`
		Direction   string   `json:"direction"`
		Bound       uint64   `json:"bound"`
		Context     string   `json:"context"`
		Proof       string   `json:"proof"`
	}
	dec := json.NewDecoder(bytes.NewReader(body))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&req); err != nil {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "body must be {commitments, direction, bound, context, proof}")
	}
	if len(req.Commitments) == 0 || len(req.Commitments) > shielded.MaxThresholdNotes {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", fmt.Sprintf("commitments must list 1 to %d notes", shielded.MaxThresholdNotes))
	}
	proof, err := hex.DecodeString(req.Proof)
	if err != nil {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "proof must be hex")
	}
	points := make([]shielded.Point, len(req.Commitments))
	for i, raw := range req.Commitments {
		b, err := hex.DecodeString(raw)
		if err != nil {
			return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "commitments must be hex")
		}
		cm, err := shielded.ParsePoint(b)
		if err != nil {
			return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "invalid commitment")
		}
		points[i] = cm
	}
	cvs := make([]shielded.Point, len(req.Commitments))
	var asset string
	var owner shielded.Point
	out := map[string]any{"direction": req.Direction, "bound": req.Bound, "context": req.Context, "valid": false}
	rejected := false
	if err := s.node.View(func(st *ledger.State) error {
		pool := st.ShieldedPool()
		for i, cm := range points {
			rec, ok := pool.Note(cm)
			if !ok {
				return apiErr(http.StatusNotFound, "UNKNOWN_NOTE", "note "+cm.String()+" not found")
			}
			if i == 0 {
				asset, owner = rec.Asset, rec.Owner
			}
			switch {
			case rec.Asset != asset:
				out["reason"] = "the notes hold different assets"
				rejected = true
				return nil
			case rec.Owner != owner:
				out["reason"] = "the notes have different owners"
				rejected = true
				return nil
			case pool.SpentNote(cm):
				// A spent note no longer counts toward what the owner holds.
				out["reason"] = "note " + cm.String() + " is spent"
				rejected = true
				return nil
			}
			cvs[i] = rec.CV
		}
		return nil
	}); err != nil {
		return err
	}
	out["asset"] = asset
	if rejected {
		return c.JSON(http.StatusOK, out)
	}
	claim := shielded.ThresholdClaim{
		Network: s.node.Status().Network, Direction: req.Direction, Bound: req.Bound, Context: []byte(req.Context),
	}
	if err := shielded.VerifyThreshold(cvs, owner, claim, proof); err != nil {
		out["reason"] = strings.TrimPrefix(err.Error(), "shielded: threshold proof: ")
		return c.JSON(http.StatusOK, out)
	}
	out["valid"] = true
	return c.JSON(http.StatusOK, out)
}

func (s *Server) getEscrow(c *echo.Context) error {
	var e protocol.Escrow
	var ok bool
	if err := s.node.View(func(st *ledger.State) error {
		var err error
		e, ok, err = st.Escrow(c.Param("id"))
		return err
	}); err != nil {
		return err
	}
	if !ok {
		return apiErr(http.StatusNotFound, "ESCROW_NOT_FOUND", "escrow not found")
	}
	if err := s.auditScope(c, e.Asset); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, e)
}

func (s *Server) getIntent(c *echo.Context) error {
	in, ok, err := s.node.Intent(c.Param("id"))
	if err != nil {
		return err
	}
	if !ok {
		return apiErr(http.StatusNotFound, "INTENT_NOT_FOUND", "intent not found")
	}
	if err := s.auditScope(c, in.Asset); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, in)
}

func (s *Server) getSubscription(c *echo.Context) error {
	sub, ok, err := s.node.Subscription(c.Param("id"))
	if err != nil {
		return err
	}
	if !ok {
		return apiErr(http.StatusNotFound, "SUBSCRIPTION_NOT_FOUND", "subscription not found")
	}
	if err := s.auditScope(c, sub.Asset); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, sub)
}

func (s *Server) getTransfer(c *echo.Context) error {
	hash := c.Param("hash")
	asOf := s.node.BlockTime() // before the lookup, so the answer is at least this new
	t, ok, err := s.node.Transfer(hash)
	if err != nil {
		return err
	}
	if !ok {
		// Once the chain is past a transaction's expiry, this answer is final.
		return c.JSON(http.StatusNotFound, map[string]any{"error": map[string]any{
			"code": "TRANSFER_NOT_FOUND", "message": "transfer not found",
			"chain": s.node.Status().Chain, "block_time": asOf,
		}})
	}
	if err := s.auditScope(c, t.Asset); err != nil {
		return err
	}
	refunded := s.node.Refunded(hash)
	out := map[string]any{
		"hash": hash, "from": t.From, "to": t.To, "asset": t.Asset,
		"amount": t.Amount, "refund_of": t.RefundOf, "refunded": refunded,
		"refundable": t.Amount - refunded,
	}
	memo, sealed := s.node.TransferMemo(hash)
	if memo != "" {
		out["memo"] = memo
	}
	if len(sealed) > 0 {
		out["memo_enc"] = base64.StdEncoding.EncodeToString(sealed)
	}
	return c.JSON(http.StatusOK, out)
}

func (s *Server) getAllowance(c *echo.Context) error {
	owner, spender, asset := c.Param("owner"), c.Param("spender"), c.Param("asset")
	var remaining, expires uint64
	if err := s.node.View(func(st *ledger.State) error {
		remaining = st.Allowance(owner, spender, asset)
		expires = st.AllowanceExpiry(owner, spender, asset)
		return nil
	}); err != nil {
		return err
	}
	return c.JSON(http.StatusOK, map[string]any{
		"owner": owner, "spender": spender, "asset": asset,
		"remaining": remaining, "expires_at": expires,
	})
}

func (s *Server) listBlocks(c *echo.Context) error {
	if err := checkQuery(c, "limit", "cursor", "order", "sort", "proposer"); err != nil {
		return err
	}
	limit, err := pageLimit(c, 50, 1000)
	if err != nil {
		return err
	}
	cursor, err := blockCursor(c)
	if err != nil {
		return err
	}
	descending, err := pageOrder(c)
	if err != nil {
		return err
	}
	if sort := c.QueryParamOr("sort", "height"); sort != "height" {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "sort must be one of: height")
	}
	blocks, next := s.node.ListBlocks(limit, cursor, !descending, c.QueryParam("proposer"))
	out := make([]map[string]any, 0, len(blocks))
	for _, b := range blocks {
		out = append(out, blockView(b))
	}
	body := map[string]any{"items": out}
	if next > 0 {
		body["next_cursor"] = next
	}
	return c.JSON(http.StatusOK, body)
}

func blockView(b ledger.Block) map[string]any {
	h, _ := b.Hash()
	var next uint64
	if b.Height > 1 {
		next = b.Height - 1
	}
	// The schema promises an array; a block with no transactions serializes
	// nil as null, which breaks clients that read .length.
	txHashes := b.TxHashes
	if txHashes == nil {
		txHashes = []string{}
	}
	return map[string]any{
		"height": b.Height, "hash": h, "time": b.Time, "proposer": b.Proposer,
		"prev_root": b.PrevRoot, "state_root": b.StateRoot, "tx_root": b.TxRoot,
		"tx_hashes": txHashes, "cursor": next,
	}
}

func (s *Server) getBlock(c *echo.Context) error {
	height, err := strconv.ParseUint(c.Param("height"), 10, 64)
	if err != nil {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "height must be a number")
	}
	b, ok := s.node.Block(height)
	if !ok {
		if oldest := s.node.OldestBlock(); oldest > 0 && height < oldest {
			return apiErr(http.StatusGone, "PRUNED",
				fmt.Sprintf("block %d pruned; available from %d", height, oldest))
		}
		return apiErr(http.StatusNotFound, "BLOCK_NOT_FOUND", "block not found")
	}
	return c.JSON(http.StatusOK, blockView(b))
}

func (s *Server) getTx(c *echo.Context) error {
	r, ok := s.node.Receipt(c.Param("hash"))
	if !ok {
		return apiErr(http.StatusNotFound, "TX_NOT_FOUND", "transaction not found")
	}
	return c.JSON(http.StatusOK, r)
}

// --- write handlers ---

const maxBody = 2 << 20

func readBody(c *echo.Context) ([]byte, error) {
	if c.Request().ContentLength > maxBody {
		return nil, apiErr(http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "request body above 2 MiB")
	}
	body, err := io.ReadAll(io.LimitReader(c.Request().Body, maxBody+1))
	if err != nil {
		return nil, err
	}
	if len(body) > maxBody {
		return nil, apiErr(http.StatusRequestEntityTooLarge, "BODY_TOO_LARGE", "request body above 2 MiB")
	}
	return body, nil
}

// txBytes accepts raw canonical CBOR or {"tx": "<base64 or hex>"}.
func txBytes(body []byte) ([]byte, error) {
	body = []byte(strings.TrimSpace(string(body)))
	if len(body) == 0 {
		return nil, apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "empty body")
	}
	if body[0] == '{' {
		var wrapper struct {
			Tx string `json:"tx"`
		}
		if err := json.Unmarshal(body, &wrapper); err != nil {
			return nil, apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "invalid JSON body")
		}
		if wrapper.Tx == "" {
			return nil, apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "tx field required")
		}
		if b, err := base64.StdEncoding.DecodeString(wrapper.Tx); err == nil {
			return b, nil
		}
		return hex.DecodeString(wrapper.Tx)
	}
	return body, nil
}

func (s *Server) submitTx(c *echo.Context) error {
	body, err := readBody(c)
	if err != nil {
		return err
	}
	raw, err := txBytes(body)
	if err != nil {
		return err
	}
	keys := c.Request().Header.Values("Idempotency-Key")
	if len(keys) > 1 || (len(keys) == 1 && keys[0] == "") {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "one non-empty Idempotency-Key required")
	}
	hash, replay, err := s.submitWithKey(c.Request().Context(), raw, c.Request().Header.Get("Idempotency-Key"), c.Request().Header.Get("Authorization"), rateKey(c))
	if err != nil {
		return mapLedgerError(err)
	}
	if replay {
		if receipt, ok := s.node.Receipt(hash); ok {
			return c.JSON(http.StatusOK, map[string]any{"hash": hash, "status": "finalized", "receipt": receipt})
		}
	} else if s.cfg.Workspace != nil {
		if actor, ok := c.Get("actor").(string); ok {
			_ = s.cfg.Workspace.Audit(actor, workspace.ActionPaymentWrite, hash, "accepted", "")
		}
	}
	return c.JSON(http.StatusAccepted, map[string]any{"hash": hash, "status": "accepted"})
}

func (s *Server) simulateTx(c *echo.Context) error {
	body, err := readBody(c)
	if err != nil {
		return err
	}
	raw, err := txBytes(body)
	if err != nil {
		return err
	}
	r, err := s.node.Simulate(raw)
	if err != nil {
		return mapLedgerError(err)
	}
	return c.JSON(http.StatusOK, r)
}

func (s *Server) produceBlock(c *echo.Context) error {
	b, err := s.node.ProduceBlock(uint64(time.Now().Unix()))
	if err != nil {
		return mapLedgerError(err)
	}
	return c.JSON(http.StatusOK, blockView(b))
}

func (s *Server) faucet(c *echo.Context) error {
	if !s.cfg.Devnet {
		return apiErr(http.StatusNotFound, "NOT_FOUND", "faucet disabled")
	}
	var req struct {
		Address string `json:"address"`
	}
	body, err := readBody(c)
	if err != nil {
		return err
	}
	if err := json.Unmarshal(body, &req); err != nil || req.Address == "" {
		return apiErr(http.StatusBadRequest, "INVALID_ARGUMENT", "address required")
	}
	hash, err := s.node.Faucet(req.Address)
	if err != nil {
		return mapLedgerError(err)
	}
	return c.JSON(http.StatusAccepted, map[string]any{"hash": hash})
}

func (s *Server) webhookKey(c *echo.Context) error {
	key := s.node.WebhookPublicKey()
	if key == "" {
		return apiErr(http.StatusNotFound, "NOT_FOUND", "webhooks disabled")
	}
	return c.JSON(http.StatusOK, map[string]string{"algorithm": "ed25519", "public_key": key})
}

// --- SSE ---

func blockEvent(b ledger.Block) node.Event {
	h, _ := b.Hash()
	return node.Event{Type: "block", Height: b.Height, Time: b.Time, Hash: h, Proposer: b.Proposer, TxHashes: b.TxHashes}
}

// --- errors ---

type apiError struct {
	status int
	code   string
	msg    string
}

func (e *apiError) Error() string { return e.code + ": " + e.msg }

func apiErr(status int, code, msg string) error {
	return &apiError{status: status, code: code, msg: msg}
}

func writeError(c *echo.Context, err error) {
	var ae *apiError
	if errors.As(err, &ae) {
		_ = c.JSON(ae.status, map[string]any{"error": map[string]string{"code": ae.code, "message": ae.msg}})
		return
	}
	var le *ledger.Error
	if errors.As(err, &le) {
		_ = c.JSON(statusFor(le.Code), map[string]any{"error": map[string]string{"code": string(le.Code), "message": le.Message}})
		return
	}
	if status := echo.StatusCode(err); status != 0 {
		_ = c.JSON(status, map[string]any{"error": map[string]string{
			"code":    strings.ToUpper(strings.ReplaceAll(http.StatusText(status), " ", "_")),
			"message": http.StatusText(status),
		}})
		return
	}
	_ = c.JSON(http.StatusInternalServerError, map[string]any{"error": map[string]string{"code": "INTERNAL", "message": err.Error()}})
}

func mapLedgerError(err error) error {
	var le *ledger.Error
	if errors.As(err, &le) {
		return &apiError{status: statusFor(le.Code), code: string(le.Code), msg: le.Message}
	}
	if errors.Is(err, node.ErrConsensus) {
		return &apiError{status: http.StatusConflict, code: "CONSENSUS", msg: err.Error()}
	}
	if errors.Is(err, idem.ErrUnavailable) {
		return &apiError{status: http.StatusServiceUnavailable, code: "IDEMPOTENCY_UNAVAILABLE",
			msg: "shared idempotency cache unavailable; retry later"}
	}
	if code, ok := protocolErrorCode(err); ok {
		return &apiError{status: http.StatusBadRequest, code: code, msg: err.Error()}
	}
	return err
}

// protocolErrorCode names wire-format failures that never reach the ledger.
func protocolErrorCode(err error) (string, bool) {
	switch {
	case errors.Is(err, protocol.ErrSignature):
		return "BAD_SIGNATURE", true
	case errors.Is(err, protocol.ErrNetwork):
		return "WRONG_NETWORK", true
	case errors.Is(err, protocol.ErrVersion), errors.Is(err, protocol.ErrValidation),
		errors.Is(err, protocol.ErrCBOR), errors.Is(err, protocol.ErrNonCanon),
		errors.Is(err, protocol.ErrCBORType), errors.Is(err, protocol.ErrCBORLimits):
		return "INVALID_SCHEMA", true
	}
	return "", false
}

func statusFor(code ledger.Code) int {
	switch code {
	case ledger.CodeUnauthorized:
		return http.StatusForbidden
	case ledger.CodeEscrowNotFound, ledger.CodeUnknownAsset, ledger.CodeRefundNotFound, ledger.CodeSubNotFound:
		return http.StatusNotFound
	case ledger.CodeLimitExceeded:
		return http.StatusTooManyRequests
	case ledger.CodeMempoolConflict:
		return http.StatusConflict
	default:
		return http.StatusBadRequest
	}
}

// --- rate limiting ---

const maxLimiterEntries = 65536

type bucket struct {
	key    string
	tokens float64
	last   time.Time
	elem   *list.Element
}

type limiter struct {
	mu      sync.Mutex
	rate    float64
	burst   float64
	buckets map[string]*bucket
	order   *list.List
	now     func() time.Time
}

func newLimiter(rate, burst int) *limiter {
	return &limiter{
		rate: float64(rate), burst: float64(burst), buckets: map[string]*bucket{},
		order: list.New(), now: time.Now,
	}
}

func (l *limiter) allow(key string) bool {
	l.mu.Lock()
	defer l.mu.Unlock()
	now := l.now()
	if b, ok := l.buckets[key]; ok {
		l.order.MoveToBack(b.elem)
		b.tokens += now.Sub(b.last).Seconds() * l.rate
		if b.tokens > l.burst {
			b.tokens = l.burst
		}
		b.last = now
		l.sweepIdle(now, b)
		if b.tokens < 1 {
			return false
		}
		b.tokens--
		return true
	}
	l.sweepIdle(now, nil)
	for l.order.Len() >= maxLimiterEntries {
		front := l.order.Front()
		if front == nil {
			break
		}
		idle := front.Value.(*bucket)
		l.order.Remove(front)
		delete(l.buckets, idle.key)
	}
	b := &bucket{key: key, tokens: l.burst - 1, last: now}
	b.elem = l.order.PushBack(b)
	l.buckets[key] = b
	return true
}

func (l *limiter) sweepIdle(now time.Time, keep *bucket) {
	for front := l.order.Front(); front != nil; front = l.order.Front() {
		idle := front.Value.(*bucket)
		if idle == keep || now.Sub(idle.last).Seconds()*l.rate < l.burst {
			break
		}
		l.order.Remove(front)
		delete(l.buckets, idle.key)
	}
}
