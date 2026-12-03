package logs

import (
	"strings"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
)

const guestInvestigationGuide = `
Investigate Linux or Windows VM guest failures using the existing Loki tools.

WORKFLOW

1. Discover available Loki instances, label names, and relevant label values.
   A label appearing in discovery does not mean every stream contains it.

2. Start with a bounded time window and specific selectors.
   Use appropriate limits to avoid expensive queries.

3. Search for recognizable failure evidence.
   For Windows storage resets, consider EventID=129, storport,
   and "Reset to device".
   For Linux, consider kernel I/O errors, filesystem errors,
   device resets, and other relevant guest failure messages.
   Prefer case-insensitive regex searches when capitalization varies.

4. If the initial scoped query returns no relevant incident evidence,
   do not conclude that no incident occurred.

   First relax unnecessary text filters and retry with the same
   bounded time window.

   If no incident is found, you MUST execute at least one bounded
   fallback query that removes a potentially restrictive identity
   label matcher, such as namespace, vm_name, os, or source.

   For example, if a namespace-scoped Windows storage-reset search
   returns no incident, retry without namespace while retaining
   a reliable selector such as source="windows_eventlog" or
   os="windows".

5. Treat label discovery as schema information, not proof that
   every stream contains every discovered label.

   When a query returns no incident, systematically relax
   restrictive identity matchers until the relevant label-gap
   possibilities have been checked, or a documented search
   boundary prevents further broadening.

   Keep time windows and result limits bounded. Use available
   alternative labels to constrain searches and avoid expensive
   indiscriminate cluster-wide queries.

   Inspect the labels on matching incident streams themselves.
   A label observed on unrelated streams cannot establish
   the identity of an unlabeled incident.


   When expected identity or provenance labels are missing,
   discover alternative label names and values using Loki.

   Consider collector, workload, component, or other available
   labels as bounded search anchors, but only when supported
   by actual label discovery.

   Do not stop after removing only the namespace selector if
   another restrictive identity or provenance selector remains.

   Inspect alternative label values before concluding that no
   matching incident evidence was found.


   REQUIRED ALTERNATIVE-LABEL FALLBACK

   If initial incident searches return no matching evidence:

   - Review the complete label-name discovery result.
   - Identify relevant labels whose values have not been inspected.
   - Retrieve values for available alternative labels, such as
     collector, workload, component, or other discovered labels.
   - Execute at least one bounded incident query using an
     independently discovered alternative label and value,
     without retaining restrictive namespace, vm_name, os,
     or source matchers.
   - If no suitable alternative label exists, explicitly report
     that limitation rather than claiming complete coverage.

   Do not treat a successful label-discovery call as equivalent
   to having searched streams associated with every label.

6. Distinguish incident discovery from VM attribution.
   A matching error message proves an event was observed.
   It does not automatically establish the originating VM.

7. Attribute an event to a VM only when direct labels, embedded
   identifiers, or independently verified correlation support it.
   A VM name appearing in another stream is not sufficient.
   Never infer identity from a suggestive VM name.

8. If namespace or VM identity is missing, report the observed
   incident separately from unverified identity.
   Do not assign an unlabeled event to the requested namespace
   without supporting evidence.

9. Distinguish explicit labels from inferred classifications.
   For example, source=windows_eventlog suggests Windows
   provenance but does not mean an os label was present.

10. For every incident-bearing stream, compare the labels actually
    present against expected identity and provenance labels:
    namespace, vm_name, os, and source.

    Explicitly name each expected label that is absent from the
    matching incident stream, and explain the resulting limitation.

    Do not treat globally discovered labels or labels on unrelated
    streams as present on the incident stream.

11. In the final response, distinguish:
    - Confirmed incident evidence
    - Verified VM and namespace identity
    - Missing telemetry labels
    - Unverified correlations
    - Search coverage and remaining uncertainty

Never conclude that no incident occurred merely because
narrow label selectors returned no matching records.
`

func initGuestInvestigationPrompts() []api.ServerPrompt {
	return []api.ServerPrompt{
		{
			RBAC:         api.RBACNone(),
			ClusterAware: new(false),
			Prompt: config.Prompt{
				Name:        "guest-log-investigation",
				Title:       "Guest Log Investigation",
				Description: "Investigate VM guest failures using Loki, including missing labels and safe identity attribution",
				Arguments: []config.PromptArgument{
					{
						Name:        "namespace",
						Description: "Optional namespace being investigated",
						Required:    false,
					},
					{
						Name:        "issue",
						Description: "Optional failure or symptom to investigate",
						Required:    false,
					},
				},
			},
			Handler: guestInvestigationHandler,
		},
	}
}

func guestInvestigationHandler(
	params api.PromptHandlerParams,
) (*api.PromptCallResult, error) {
	args := params.GetArguments()

	var b strings.Builder
	b.WriteString(guestInvestigationGuide)

	if namespace := args["namespace"]; namespace != "" {
		b.WriteString("\nRequested namespace: ")
		b.WriteString(namespace)
		b.WriteString("\nTreat this as the investigation target, not proof of event identity.\n")
	}

	if issue := args["issue"]; issue != "" {
		b.WriteString("\nReported issue: ")
		b.WriteString(issue)
		b.WriteString("\n")
	}

	return api.NewPromptCallResult(
		"Guest log investigation guidance",
		[]api.PromptMessage{
			{
				Role: "user",
				Content: api.PromptContent{
					Type: "text",
					Text: b.String(),
				},
			},
		},
		nil,
	), nil
}
