package korrel8r

import (
	"context"
	"sync"
	"time"

	"github.com/containers/kubernetes-mcp-server/pkg/mcplog" //nolint:staticcheck // MCP logging deprecated (SEP-2577)
	"github.com/containers/kubernetes-mcp-server/pkg/obs/korrel8r/discovery"
	"github.com/modelcontextprotocol/go-sdk/mcp"
)

// Session choices are dropped after choiceIdleTimeout without use. Long, so a
// choice does not vanish in the middle of a conversation.
const (
	choiceIdleTimeout   = 24 * time.Hour
	choiceSweepInterval = 10 * time.Minute
)

// choices holds the instance each MCP session selected. Korrel8r tools are
// not cluster-aware, so they always use the default cluster and a session has
// at most one choice. The zero value is ready to use and safe for concurrent use.
type choices struct {
	mu        sync.Mutex
	sessions  map[string]*choice
	lastSweep time.Time
	now       func() time.Time // For tests; time.Now if nil.
}

type choice struct {
	instance discovery.Instance
	lastUsed time.Time
}

func (c *choices) get(session string) (discovery.Instance, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock()
	c.sweep(now)
	ch := c.sessions[session]
	if ch == nil {
		return discovery.Instance{}, false
	}
	ch.lastUsed = now
	return ch.instance, true
}

func (c *choices) set(session string, inst discovery.Instance) {
	c.mu.Lock()
	defer c.mu.Unlock()
	now := c.clock()
	c.sweep(now)
	if c.sessions == nil {
		c.sessions = map[string]*choice{}
	}
	c.sessions[session] = &choice{instance: inst, lastUsed: now}
}

func (c *choices) clock() time.Time {
	if c.now != nil {
		return c.now()
	}
	return time.Now()
}

// sweep removes idle sessions, at most once per choiceSweepInterval. Caller holds mu.
func (c *choices) sweep(now time.Time) {
	if now.Sub(c.lastSweep) < choiceSweepInterval {
		return
	}
	c.lastSweep = now
	for id, ch := range c.sessions {
		if now.Sub(ch.lastUsed) > choiceIdleTimeout {
			delete(c.sessions, id)
		}
	}
}

// sessionID returns the MCP session ID, or "" when there is none (e.g. STDIO,
// which serves a single client).
func sessionID(ctx context.Context) string {
	if session, ok := ctx.Value(mcplog.MCPSessionContextKey).(*mcp.ServerSession); ok && session != nil {
		return session.ID()
	}
	return ""
}
