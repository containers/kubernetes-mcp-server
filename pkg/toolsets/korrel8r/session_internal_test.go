package korrel8r

// Internal test: idle-entry reaping is not observable through the public API.

import (
	"testing"
	"time"

	"github.com/containers/kubernetes-mcp-server/pkg/obs/korrel8r/discovery"
	"github.com/stretchr/testify/suite"
)

type ChoicesSuite struct{ suite.Suite }

func TestChoices(t *testing.T) { suite.Run(t, new(ChoicesSuite)) }

func (s *ChoicesSuite) TestChoices() {
	a := discovery.Instance{Namespace: "a", Name: "k", URL: "https://a"}
	b := discovery.Instance{Namespace: "b", Name: "k", URL: "https://b"}
	s.Run("sessions are independent and setting replaces", func() {
		var c choices
		c.set("s1", a)
		c.set("s2", b)
		got, ok := c.get("s1")
		s.True(ok)
		s.Equal(a, got)
		got, _ = c.get("s2")
		s.Equal(b, got)
		c.set("s1", b)
		got, _ = c.get("s1")
		s.Equal(b, got)
		_, ok = c.get("s3")
		s.False(ok)
	})
	s.Run("idle entries are reaped, recent entries survive", func() {
		now := time.Unix(0, 0)
		c := choices{now: func() time.Time { return now }}
		c.set("idle", a)
		c.set("busy", b)
		now = now.Add(choiceIdleTimeout - time.Minute)
		_, ok := c.get("busy") // Refresh busy.
		s.True(ok)
		now = now.Add(choiceSweepInterval + 2*time.Minute)
		c.set("other", a) // Triggers a sweep.
		_, ok = c.get("idle")
		s.False(ok, "idle session should be reaped")
		_, ok = c.get("busy")
		s.True(ok, "recently used session should survive")
	})
}
