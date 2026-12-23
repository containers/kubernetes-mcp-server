package test

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"
	"github.com/stretchr/testify/require"
)

// McpClientOption configures McpClient creation
type McpClientOption interface {
	apply(*mcpClientConfig)
}

type mcpClientConfig struct {
	headers              map[string]string
	clientInfo           *mcp.Implementation
	endpoint             string
	allowConnectionError bool
	elicitationHandler   func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error)
	capabilities         *mcp.ClientCapabilities
}

// httpHeaderOption sets custom HTTP headers
type httpHeaderOption struct {
	headers map[string]string
}

func (o httpHeaderOption) apply(c *mcpClientConfig) {
	if c.headers == nil {
		c.headers = make(map[string]string)
	}
	for k, v := range o.headers {
		c.headers[k] = v
	}
}

// WithHTTPHeaders sets custom HTTP headers for the MCP client transport
func WithHTTPHeaders(headers map[string]string) McpClientOption {
	return httpHeaderOption{headers: headers}
}

// clientInfoOption sets custom client info
type clientInfoOption struct {
	info mcp.Implementation
}

func (o clientInfoOption) apply(c *mcpClientConfig) {
	c.clientInfo = &o.info
}

// WithClientInfo sets custom MCP client info for initialization
func WithClientInfo(name, version string) McpClientOption {
	return clientInfoOption{info: mcp.Implementation{Name: name, Version: version}}
}

// WithEmptyClientInfo sets empty MCP client info for initialization
func WithEmptyClientInfo() McpClientOption {
	return clientInfoOption{info: mcp.Implementation{}}
}

// endpointOption sets a custom endpoint URL instead of using httptest.Server
type endpointOption struct {
	endpoint string
}

func (o endpointOption) apply(c *mcpClientConfig) {
	c.endpoint = o.endpoint
}

// WithEndpoint sets a custom endpoint URL for the MCP client.
// When set, no httptest.Server will be created and the provided URL will be used directly.
// The URL should include the full path (e.g., "http://localhost:8080/mcp").
func WithEndpoint(endpoint string) McpClientOption {
	return endpointOption{endpoint: endpoint}
}

// allowConnectionErrorOption allows connection errors without failing the test
type allowConnectionErrorOption struct{}

func (o allowConnectionErrorOption) apply(c *mcpClientConfig) {
	c.allowConnectionError = true
}

// WithAllowConnectionError allows connection errors without failing the test.
// When set, connection failures will result in a nil Session instead of a test failure.
// Useful for testing authentication/authorization scenarios where connection rejection is expected.
func WithAllowConnectionError() McpClientOption {
	return allowConnectionErrorOption{}
}

// elicitationHandlerOption sets a custom elicitation handler on the MCP client
type elicitationHandlerOption struct {
	handler func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error)
}

func (o elicitationHandlerOption) apply(c *mcpClientConfig) {
	c.elicitationHandler = o.handler
}

// WithElicitationHandler sets an elicitation handler on the MCP client.
// When set, the client advertises elicitation support and the handler is invoked
// when the server sends an elicitation request during tool execution.
func WithElicitationHandler(handler func(context.Context, *mcp.ElicitRequest) (*mcp.ElicitResult, error)) McpClientOption {
	return elicitationHandlerOption{handler: handler}
}

// clientCapabilitiesOption sets custom client capabilities on the MCP client
type clientCapabilitiesOption struct {
	capabilities *mcp.ClientCapabilities
}

func (o clientCapabilitiesOption) apply(c *mcpClientConfig) {
	c.capabilities = o.capabilities
}

// WithClientCapabilities sets explicit client capabilities on the MCP client.
// This overrides capabilities inferred from handlers (e.g., elicitation mode support).
func WithClientCapabilities(capabilities *mcp.ClientCapabilities) McpClientOption {
	return clientCapabilitiesOption{capabilities: capabilities}
}

// headerRoundTripper injects HTTP headers into requests
type headerRoundTripper struct {
	base    http.RoundTripper
	headers map[string]string
}

func (h *headerRoundTripper) RoundTrip(req *http.Request) (*http.Response, error) {
	for k, v := range h.headers {
		if strings.EqualFold(k, "Host") {
			req.Host = v
		} else {
			req.Header.Set(k, v)
		}
	}
	return h.base.RoundTrip(req)
}

// CapturedNotification represents a captured MCP notification for testing
type CapturedNotification struct {
	Method string
	Params any
}

type McpClient struct {
	ctx              context.Context
	testServer       *httptest.Server
	endpoint         string
	client           *mcp.Client
	Session          *mcp.ClientSession
	InitializeResult *mcp.InitializeResult
	notifications    *NotificationCapture
}

// NewMcpClient creates a new MCP test client.
//
// When an http.Handler is provided, an httptest.Server is created automatically.
// Alternatively, use WithEndpoint() option to connect to an existing server URL.
//
// Example with handler:
//
//	client := test.NewMcpClient(t, myHandler)
//
// Example with endpoint:
//
//	client := test.NewMcpClient(t, nil, test.WithEndpoint("http://localhost:8080/mcp"))
func NewMcpClient(t *testing.T, mcpHttpServer http.Handler, options ...McpClientOption) *McpClient {
	cfg := &mcpClientConfig{
		clientInfo: &mcp.Implementation{Name: "test", Version: "1.33.7"},
	}
	for _, opt := range options {
		opt.apply(cfg)
	}

	// Validate configuration
	if mcpHttpServer == nil && cfg.endpoint == "" {
		require.Fail(t, "Either mcpHttpServer or WithEndpoint() option must be provided")
		return nil
	}

	// Initialize notification capture immediately. Notifications are always captured
	// from the moment the client connects. Use StartCapturingNotifications() to mark
	// where a test starts waiting for specific notifications.
	ret := &McpClient{
		ctx: t.Context(),
		notifications: &NotificationCapture{
			notifications: make([]*CapturedNotification, 0),
			signal:        make(chan struct{}, 1),
		},
	}

	// Determine the endpoint URL
	var endpoint string
	if cfg.endpoint != "" {
		endpoint = cfg.endpoint
	} else {
		ret.testServer = httptest.NewServer(mcpHttpServer)
		endpoint = ret.testServer.URL + "/mcp"
	}
	ret.endpoint = endpoint

	// Create HTTP client with custom headers if provided
	httpClient := http.DefaultClient
	if len(cfg.headers) > 0 {
		httpClient = &http.Client{
			Transport: &headerRoundTripper{
				base:    http.DefaultTransport,
				headers: cfg.headers,
			},
		}
	}

	// Create go-sdk client with notification handlers
	clientOptions := &mcp.ClientOptions{
		ElicitationHandler: cfg.elicitationHandler,
		Capabilities:       cfg.capabilities,
		ToolListChangedHandler: func(_ context.Context, req *mcp.ToolListChangedRequest) {
			ret.notifications.capture(&CapturedNotification{
				Method: "notifications/tools/list_changed",
				Params: req.Params,
			})
		},
		PromptListChangedHandler: func(_ context.Context, req *mcp.PromptListChangedRequest) {
			ret.notifications.capture(&CapturedNotification{
				Method: "notifications/prompts/list_changed",
				Params: req.Params,
			})
		},
		ResourceListChangedHandler: func(_ context.Context, req *mcp.ResourceListChangedRequest) {
			ret.notifications.capture(&CapturedNotification{
				Method: "notifications/resources/list_changed",
				Params: req.Params,
			})
		},
		// nolint:staticcheck // Keeping Logging handler while supporting both old and new MCP spec versions
		LoggingMessageHandler: func(_ context.Context, req *mcp.LoggingMessageRequest) {
			ret.notifications.capture(&CapturedNotification{
				Method: "notifications/message",
				Params: req.Params,
			})
		},
	}

	ret.client = mcp.NewClient(cfg.clientInfo, clientOptions)

	// Create transport with StreamableClientTransport
	transport := &mcp.StreamableClientTransport{
		Endpoint:   endpoint,
		HTTPClient: httpClient,
	}

	var err error
	ret.Session, err = ret.client.Connect(t.Context(), transport, nil)
	if err != nil {
		if cfg.allowConnectionError {
			// Connection error is allowed, return client with nil session
			ret.Session = nil
			return ret
		}
		require.NoError(t, err, "Expected no error connecting MCP client")
	}

	if ret.Session != nil {
		ret.InitializeResult = ret.Session.InitializeResult()
	}
	return ret
}

func (m *McpClient) Close() {
	if m.Session != nil {
		_ = m.Session.Close()
	}
	if m.testServer != nil {
		m.testServer.Close()
	}
}

// CallTool helper function to call a tool by name with arguments
func (m *McpClient) CallTool(name string, args map[string]any) (*mcp.CallToolResult, error) {
	return m.Session.CallTool(m.ctx, &mcp.CallToolParams{
		Name:      name,
		Arguments: args,
	})
}

// CallToolRaw sends a raw JSON-RPC tools/call request bypassing the go-sdk client.
// This allows sending requests exactly as a non-go-sdk MCP client would, without
// the go-sdk's automatic normalization (e.g., the go-sdk always adds "arguments": {}
// even when nil).
// The jsonParams is the raw JSON for the "params" field of the JSON-RPC request.
func (m *McpClient) CallToolRaw(t *testing.T, jsonParams string) *http.Response {
	t.Helper()
	body := fmt.Sprintf(`{"jsonrpc":"2.0","id":99,"method":"tools/call","params":%s}`, jsonParams)
	return McpRawPost(t, m.endpoint, m.Session.ID(), body)
}

// McpRawPost sends a raw JSON-RPC request to an MCP HTTP endpoint.
// This is useful for testing MCP protocol edge cases that can't be reproduced through
// the go-sdk client due to its automatic normalization (e.g., always adding "arguments": {},
// always setting clientInfo).
// The jsonBody should be a complete JSON-RPC message.
func McpRawPost(t *testing.T, endpoint, sessionID, jsonBody string) *http.Response {
	t.Helper()
	req, err := http.NewRequest(http.MethodPost, endpoint, strings.NewReader(jsonBody))
	require.NoError(t, err)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	if sessionID != "" {
		req.Header.Set("Mcp-Session-Id", sessionID)
	}
	resp, err := http.DefaultClient.Do(req)
	require.NoError(t, err)
	return resp
}

// ListTools helper function to list available tools
func (m *McpClient) ListTools() (*mcp.ListToolsResult, error) {
	return m.Session.ListTools(m.ctx, &mcp.ListToolsParams{})
}

// ListPrompts helper function to list available prompts
func (m *McpClient) ListPrompts() (*mcp.ListPromptsResult, error) {
	return m.Session.ListPrompts(m.ctx, &mcp.ListPromptsParams{})
}

// ListResources helper function to list available resources
func (m *McpClient) ListResources() (*mcp.ListResourcesResult, error) {
	return m.Session.ListResources(m.ctx, &mcp.ListResourcesParams{})
}

// ReadResource helper function to read a resource by URI
func (m *McpClient) ReadResource(uri string) (*mcp.ReadResourceResult, error) {
	return m.Session.ReadResource(m.ctx, &mcp.ReadResourceParams{URI: uri})
}

// ListResourceTemplates helper function to list available resource templates
func (m *McpClient) ListResourceTemplates() (*mcp.ListResourceTemplatesResult, error) {
	return m.Session.ListResourceTemplates(m.ctx, &mcp.ListResourceTemplatesParams{})
}

// GetPrompt helper function to get a prompt by name
func (m *McpClient) GetPrompt(name string, arguments map[string]string) (*mcp.GetPromptResult, error) {
	return m.Session.GetPrompt(m.ctx, &mcp.GetPromptParams{
		Name:      name,
		Arguments: arguments,
	})
}

// SetLoggingLevel sets the logging level on the server
func (m *McpClient) SetLoggingLevel(level mcp.LoggingLevel) error { //nolint:staticcheck // MCP logging deprecated (SEP-2577)
	return m.Session.SetLoggingLevel(m.ctx, &mcp.SetLoggingLevelParams{ //nolint:staticcheck // MCP logging deprecated (SEP-2577)
		Level: level,
	})
}

// NotificationCapture captures MCP notifications for testing.
// Use StartCapturingNotifications to begin capturing, then RequireNotification to retrieve.
type NotificationCapture struct {
	mu            sync.RWMutex
	notifications []*CapturedNotification
	start         int           // index of the first notification the Require* helpers consider
	signal        chan struct{} // signals when new notifications arrive
}

func (c *NotificationCapture) capture(n *CapturedNotification) {
	c.mu.Lock()
	c.notifications = append(c.notifications, n)
	c.mu.Unlock()
	// Signal that a new notification arrived (non-blocking)
	select {
	case c.signal <- struct{}{}:
	default:
	}
}

// StartCapturingNotifications returns the notification capture for waiting on notifications.
// Only notifications received after this call are considered by the Require* helpers, so a
// notification triggered by an earlier step of the same test cannot satisfy a later wait.
func (m *McpClient) StartCapturingNotifications() *NotificationCapture {
	m.notifications.mu.Lock()
	m.notifications.start = len(m.notifications.notifications)
	m.notifications.mu.Unlock()
	return m.notifications
}

// RequireNotification waits for a notification matching the specified method and fails the test if not received.
// Iterates through the captured notifications looking for a match, waiting for new ones if needed.
// A match is consumed: the next call waits for a later notification.
// The method parameter specifies which notification method to wait for (e.g., "notifications/tools/list_changed").
//
// Timeout recommendations:
//   - 2 seconds: For immediate notifications like log messages after tool calls
//   - 5 seconds: For notifications involving file system or cluster state changes (kubeconfig, API groups)
func (c *NotificationCapture) RequireNotification(t *testing.T, timeout time.Duration, method string) *CapturedNotification {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	for {
		// Check all notifications we haven't checked yet
		c.mu.Lock()
		for i := c.start; i < len(c.notifications); i++ {
			if c.notifications[i].Method == method {
				n := c.notifications[i]
				c.start = i + 1
				c.mu.Unlock()
				return n
			}
		}
		c.mu.Unlock()

		// Wait for new notifications or timeout
		select {
		case <-c.signal:
			// New notification arrived, loop and check it
		case <-ctx.Done():
			require.Fail(t, "timeout waiting for MCP notification", "method: %s", method)
			return nil
		}
	}
}

// LogNotification represents a parsed MCP logging notification.
// Used for asserting log messages sent to MCP clients during error handling.
type LogNotification struct {
	// Level is the log severity level (debug, info, notice, warning, error, critical, alert, emergency)
	Level string
	// Logger is the name of the logger that generated the message
	Logger string
	// Data contains the log message content
	Data string
}

// parseLogNotification extracts log information from a CapturedNotification.
// Returns nil if the notification is not a valid logging notification.
func parseLogNotification(notification *CapturedNotification) *LogNotification {
	if notification == nil {
		return nil
	}

	// The Params field should be *mcp.LoggingMessageParams
	if params, ok := notification.Params.(*mcp.LoggingMessageParams); ok { //nolint:staticcheck // MCP logging deprecated (SEP-2577)
		// Convert Data to string
		var dataStr string
		switch v := params.Data.(type) {
		case string:
			dataStr = v
		default:
			dataBytes, _ := json.Marshal(v)
			dataStr = string(dataBytes)
		}
		return &LogNotification{
			Level:  string(params.Level),
			Logger: params.Logger,
			Data:   dataStr,
		}
	}

	return nil
}

// RequireLogNotification waits for a logging notification and returns it parsed.
// Filters for "notifications/message" method and fails the test if not received within timeout.
//
// Timeout recommendations:
//   - 2 seconds: Standard timeout for log notifications after tool calls (recommended default)
func (c *NotificationCapture) RequireLogNotification(t *testing.T, timeout time.Duration) *LogNotification {
	notification := c.RequireNotification(t, timeout, "notifications/message")
	logNotification := parseLogNotification(notification)
	require.NotNil(t, logNotification, "failed to parse log notification")
	return logNotification
}

// RequireNoLogNotification asserts that no logging notification is received within the given timeout.
// Use this to verify that non-Kubernetes errors do not produce MCP log notifications.
func (c *NotificationCapture) RequireNoLogNotification(t *testing.T, timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()

	for {
		c.mu.RLock()
		for _, n := range c.notifications[c.start:] {
			if n.Method == "notifications/message" {
				c.mu.RUnlock()
				require.Fail(t, "unexpected log notification received", "notification: %v", n)
				return
			}
		}
		c.mu.RUnlock()

		select {
		case <-c.signal:
			// New notification arrived, check it
		case <-ctx.Done():
			// Timeout with no log notification — success
			return
		}
	}
}
