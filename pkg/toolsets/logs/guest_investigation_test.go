package logs

import (
	"context"
	"strings"
	"testing"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
)

func TestGuestInvestigationPromptRegistration(t *testing.T) {
	prompts := initGuestInvestigationPrompts()

	if len(prompts) != 1 {
		t.Fatalf("expected one prompt, got %d", len(prompts))
	}

	prompt := prompts[0]

	if prompt.Prompt.Name != "guest-log-investigation" {
		t.Fatalf("unexpected prompt: %s", prompt.Prompt.Name)
	}

	if prompt.Handler == nil {
		t.Fatal("prompt handler is nil")
	}

	if prompt.IsClusterAware() {
		t.Fatal("guest investigation prompt must not be cluster-aware")
	}

	if err := prompt.RBAC.Validate(); err != nil {
		t.Fatalf("invalid prompt RBAC metadata: %v", err)
	}

}

func TestGuestInvestigationGuidance(t *testing.T) {
	required := []string{
		"loki",
		"namespace",
		"vm_name",
		"os",
		"source",
		"EventID=129",
		"case-insensitive",
		"identity",
		"uncertainty",
	}

	text := strings.ToLower(guestInvestigationGuide)

	for _, item := range required {
		if !strings.Contains(text, strings.ToLower(item)) {
			t.Errorf("missing guidance: %s", item)
		}
	}
}

type guestPromptRequest struct {
	args map[string]string
}

func (r guestPromptRequest) GetArguments() map[string]string {
	return r.args
}

func TestGuestInvestigationHandler(t *testing.T) {
	tests := []struct {
		name     string
		args     map[string]string
		expected []string
	}{
		{
			name: "without arguments",
			args: map[string]string{},
			expected: []string{
				"EventID=129",
				"vm_name",
				"namespace",
				"uncertainty",
			},
		},
		{
			name: "with namespace and issue",
			args: map[string]string{
				"namespace": "production-vms",
				"issue":     "Windows storage reset",
			},
			expected: []string{
				"production-vms",
				"Windows storage reset",
				"not proof of event identity",
			},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			params := api.PromptHandlerParams{
				Request: guestPromptRequest{args: tt.args},
			}

			result, err := guestInvestigationHandler(params)
			if err != nil {
				t.Fatalf("handler failed: %v", err)
			}
			if result == nil {
				t.Fatal("nil prompt result")
			}
			if result.Error != nil {
				t.Fatalf("prompt result error: %v", result.Error)
			}
			if len(result.Messages) != 1 {
				t.Fatalf(
					"expected one message, got %d",
					len(result.Messages),
				)
			}

			message := result.Messages[0]
			if message.Role != "user" {
				t.Fatalf("unexpected role: %s", message.Role)
			}

			content := message.Content.Text
			for _, expected := range tt.expected {
				if !strings.Contains(content, expected) {
					t.Errorf("missing expected text: %q", expected)
				}
			}
		})
	}
}

func TestGuestInvestigationRequiresFallbackSearch(t *testing.T) {
	required := []string{
		"MUST execute at least one bounded",
		"fallback query",
		"removes a potentially restrictive identity",
		"retry without namespace",
		`source="windows_eventlog"`,
		`os="windows"`,
		"Inspect the labels on matching incident streams",
		"cannot establish",
	}

	for _, phrase := range required {
		if !strings.Contains(guestInvestigationGuide, phrase) {
			t.Errorf("missing mandatory fallback guidance: %q", phrase)
		}
	}
}

func TestGuestInvestigationAlternativeLabelFallback(t *testing.T) {
	required := []string{
		"alternative label names and values",
		"collector",
		"another restrictive identity or provenance selector",
		"matching incident evidence",
	}

	guidance := strings.ToLower(guestInvestigationGuide)

	for _, phrase := range required {
		if !strings.Contains(guidance, strings.ToLower(phrase)) {
			t.Errorf("missing alternative-label guidance: %s", phrase)
		}
	}
}

func TestGuestInvestigationRequiresAlternativeLabelQuery(t *testing.T) {
	required := []string{
		"required alternative-label fallback",
		"complete label-name discovery result",
		"retrieve values for available alternative labels",
		"execute at least one bounded incident query",
		"without retaining restrictive namespace",
	}

	guidance := strings.ToLower(guestInvestigationGuide)

	for _, phrase := range required {
		if !strings.Contains(guidance, phrase) {
			t.Errorf("missing required fallback guidance: %s", phrase)
		}
	}
}

func TestLogsToolsetExposesGuestInvestigationPrompt(t *testing.T) {
	toolset := &Toolset{}

	prompts := toolset.GetPrompts(context.Background(), api.ToolsetContext{})

	if len(prompts) != 1 {
		t.Fatalf("expected one registered prompt, got %d", len(prompts))
	}

	if prompts[0].Prompt.Name != "guest-log-investigation" {
		t.Fatalf("unexpected prompt: %s", prompts[0].Prompt.Name)
	}

	if prompts[0].Handler == nil {
		t.Fatal("registered prompt has no handler")
	}

	if err := prompts[0].RBAC.Validate(); err != nil {
		t.Fatalf("invalid prompt RBAC metadata: %v", err)
	}
}
