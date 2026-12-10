package core

import (
	"bytes"
	"errors"
	"fmt"
	"regexp"
	"time"

	"github.com/google/jsonschema-go/jsonschema"
	"k8s.io/apimachinery/pkg/api/resource"
	"k8s.io/kubectl/pkg/metricsutil"
	"k8s.io/utils/ptr"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
	"github.com/containers/kubernetes-mcp-server/pkg/mcpapps"
	"github.com/containers/kubernetes-mcp-server/pkg/output"
)

func initPods(inspector api.ClusterInspector) []api.ServerTool {
	return []api.ServerTool{
		{Tool: api.Tool{
			Name:        "pods_list",
			Description: "List all the Kubernetes pods in the current cluster from all namespaces." + ListPageSentence,
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: PageProperties(map[string]*jsonschema.Schema{
					"labelSelector": {
						Type:        "string",
						Description: "Optional Kubernetes label selector (e.g. 'app=myapp,env=prod' or 'app in (myapp,yourapp)'), use this option when you want to filter the pods by label",
						Pattern:     REGEX_LABELSELECTOR_VALID_CHARS,
					},
					"fieldSelector": {
						Type:        "string",
						Description: "Optional Kubernetes field selector to filter pods by field values (e.g. 'status.phase=Running', 'spec.nodeName=node1'). Supported fields: metadata.name, metadata.namespace, spec.nodeName, spec.restartPolicy, spec.schedulerName, spec.serviceAccountName, status.phase (Pending/Running/Succeeded/Failed/Unknown), status.podIP, status.nominatedNodeName. Note: CrashLoopBackOff is a container state, not a pod phase, so it cannot be filtered directly. See https://kubernetes.io/docs/concepts/overview/working-with-objects/field-selectors/",
						Pattern:     REGEX_FIELDSELECTOR,
					},
				}),
			},
			Annotations: api.ToolAnnotations{
				Title:           "Pods: List",
				ReadOnlyHint:    ptr.To(true),
				DestructiveHint: ptr.To(false),
				OpenWorldHint:   ptr.To(true),
			},
		}, RBAC: api.RBACBounded(api.RBACRequirement{
			Verbs:     []string{"list"},
			Target:    api.RBACTarget{Resource: &api.RBACResourceTarget{Resource: "pods"}},
			Namespace: &api.RBACNamespace{AllNamespaces: true},
		}), Handler: podsListInAllNamespaces,
			App: mcpapps.Table("ui://kubernetes-mcp-server/pods-list", "Pods list", mcpapps.WithDescription("Interactive table of Kubernetes pods"))},
		{Tool: api.Tool{
			Name:        "pods_list_in_namespace",
			Description: "List all the Kubernetes pods in the specified namespace in the current cluster." + ListPageSentence,
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: PageProperties(map[string]*jsonschema.Schema{
					"namespace": {
						Type:        "string",
						Description: "Namespace to list pods from",
					},
					"labelSelector": {
						Type:        "string",
						Description: "Optional Kubernetes label selector (e.g. 'app=myapp,env=prod' or 'app in (myapp,yourapp)'), use this option when you want to filter the pods by label",
						Pattern:     REGEX_LABELSELECTOR_VALID_CHARS,
					},
					"fieldSelector": {
						Type:        "string",
						Description: "Optional Kubernetes field selector to filter pods by field values (e.g. 'status.phase=Running', 'spec.nodeName=node1'). Supported fields: metadata.name, metadata.namespace, spec.nodeName, spec.restartPolicy, spec.schedulerName, spec.serviceAccountName, status.phase (Pending/Running/Succeeded/Failed/Unknown), status.podIP, status.nominatedNodeName. Note: CrashLoopBackOff is a container state, not a pod phase, so it cannot be filtered directly. See https://kubernetes.io/docs/concepts/overview/working-with-objects/field-selectors/",
						Pattern:     REGEX_FIELDSELECTOR,
					},
				}),
				Required: []string{"namespace"},
			},
			Annotations: api.ToolAnnotations{
				Title:           "Pods: List in Namespace",
				ReadOnlyHint:    ptr.To(true),
				DestructiveHint: ptr.To(false),
				OpenWorldHint:   ptr.To(true),
			},
		}, RBAC: api.RBACBounded(api.RBACRequirement{
			Verbs:     []string{"list"},
			Target:    api.RBACTarget{Resource: &api.RBACResourceTarget{Resource: "pods"}},
			Namespace: &api.RBACNamespace{Argument: "namespace"},
		}), Handler: podsListInNamespace,
			App: mcpapps.Table("ui://kubernetes-mcp-server/pods-list-in-namespace", "Pods list in namespace", mcpapps.WithDescription("Interactive table of Kubernetes pods"))},
		{Tool: api.Tool{
			Name:        "pods_get",
			Description: "Get a Kubernetes Pod in the current or provided namespace with the provided name",
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"namespace": {
						Type:        "string",
						Description: "Namespace to get the Pod from",
					},
					"name": {
						Type:        "string",
						Description: "Name of the Pod",
					},
				},
				Required: []string{"name"},
			},
			Annotations: api.ToolAnnotations{
				Title:           "Pods: Get",
				ReadOnlyHint:    ptr.To(true),
				DestructiveHint: ptr.To(false),
				OpenWorldHint:   ptr.To(true),
			},
		}, RBAC: api.RBACBounded(api.RBACRequirement{
			Verbs:        []string{"get"},
			Target:       api.RBACTarget{Resource: &api.RBACResourceTarget{Resource: "pods"}},
			Namespace:    &api.RBACNamespace{Argument: "namespace"},
			ResourceName: &api.RBACResourceName{Argument: "name"},
		}), Handler: podsGet,
			App: mcpapps.Resource("ui://kubernetes-mcp-server/pods-get", "Pod details", mcpapps.WithDescription("Interactive Kubernetes Pod details"))},
		{Tool: api.Tool{
			Name:        "pods_delete",
			Description: "Delete a Kubernetes Pod in the current or provided namespace with the provided name",
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"namespace": {
						Type:        "string",
						Description: "Namespace to delete the Pod from",
					},
					"name": {
						Type:        "string",
						Description: "Name of the Pod to delete",
					},
				},
				Required: []string{"name"},
			},
			Annotations: api.ToolAnnotations{
				Title:           "Pods: Delete",
				DestructiveHint: ptr.To(true),
				IdempotentHint:  ptr.To(true),
				OpenWorldHint:   ptr.To(true),
			},
		}, RBAC: api.RBACBounded(
			api.RBACRequirement{
				Verbs:        []string{"get", "delete"},
				Target:       api.RBACTarget{Resource: &api.RBACResourceTarget{Resource: "pods"}},
				Namespace:    &api.RBACNamespace{Argument: "namespace"},
				ResourceName: &api.RBACResourceName{Argument: "name"},
			},
			api.RBACRequirement{
				Verbs:     []string{"list", "delete"},
				Target:    api.RBACTarget{Resource: &api.RBACResourceTarget{Resource: "services"}},
				Namespace: &api.RBACNamespace{Argument: "namespace"},
			},
			api.RBACRequirement{
				Verbs: []string{"list", "delete"},
				Target: api.RBACTarget{Resource: &api.RBACResourceTarget{
					APIGroup: "route.openshift.io",
					Resource: "routes",
				}},
				Namespace: &api.RBACNamespace{Argument: "namespace"},
			},
		), Handler: podsDelete},
		{Tool: api.Tool{
			Name:        "pods_top",
			Description: "List the resource consumption (CPU and memory) as recorded by the Kubernetes Metrics Server for the specified Kubernetes Pods in the all namespaces, the provided namespace, or the current namespace." + ListPageSentence,
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: PageProperties(map[string]*jsonschema.Schema{
					"all_namespaces": {
						Type:        "boolean",
						Description: "If true, list the resource consumption for all Pods in all namespaces. If false, list the resource consumption for Pods in the provided namespace or the current namespace",
						Default:     api.ToRawMessage(true),
					},
					"namespace": {
						Type:        "string",
						Description: "Namespace to get the Pods resource consumption from (Optional, current namespace if not provided and all_namespaces is false)",
					},
					"name": {
						Type:        "string",
						Description: "Name of the Pod to get the resource consumption from (Optional, all Pods in the namespace if not provided)",
					},
					"label_selector": {
						Type:        "string",
						Description: "Kubernetes label selector (e.g. 'app=myapp,env=prod' or 'app in (myapp,yourapp)'), use this option when you want to filter the pods by label (Optional, only applicable when name is not provided)",
						Pattern:     REGEX_LABELSELECTOR_VALID_CHARS,
					},
				}),
			},
			Annotations: api.ToolAnnotations{
				Title:           "Pods: Top",
				ReadOnlyHint:    ptr.To(true),
				DestructiveHint: ptr.To(false),
				IdempotentHint:  ptr.To(true),
				OpenWorldHint:   ptr.To(true),
			},
		}, RBAC: api.RBACBounded(api.RBACRequirement{
			Verbs: []string{"get", "list"},
			Target: api.RBACTarget{Resource: &api.RBACResourceTarget{
				APIGroup: "metrics.k8s.io",
				Resource: "pods",
			}},
			// Keep the v1alpha1 contract conservative and simple. A future version can
			// narrow this based on namespace and all_namespaces arguments.
			Namespace: &api.RBACNamespace{AllNamespaces: true},
		}), Handler: podsTop,
			App: mcpapps.Metrics("ui://kubernetes-mcp-server/pods-top", "Pod metrics", mcpapps.WithDescription("Interactive CPU and memory metrics for Kubernetes pods")),
			TargetCompatibilityFilters: []api.TargetCompatibilityFilter{
				kubernetes.HasPodMetrics(inspector),
			},
		},
		{Tool: api.Tool{
			Name:        "pods_exec",
			Description: "Execute a command in a Kubernetes Pod (shell access, run commands in container) in the current or provided namespace with the provided name and command",
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"namespace": {
						Type:        "string",
						Description: "Namespace of the Pod where the command will be executed",
					},
					"name": {
						Type:        "string",
						Description: "Name of the Pod where the command will be executed",
					},
					"command": {
						Type:        "array",
						Description: "Command to execute in the Pod container. The first item is the command to be run, and the rest are the arguments to that command. Example: [\"ls\", \"-l\", \"/tmp\"]",
						Items: &jsonschema.Schema{
							Type: "string",
						},
					},
					"container": {
						Type:        "string",
						Description: "Name of the Pod container where the command will be executed (Optional)",
					},
				},
				Required: []string{"name", "command"},
			},
			Annotations: api.ToolAnnotations{
				Title:           "Pods: Exec",
				DestructiveHint: ptr.To(true), // Depending on the Pod's entrypoint, executing certain commands may kill the Pod
				OpenWorldHint:   ptr.To(true),
			},
		}, RBAC: api.RBACBounded(
			api.RBACRequirement{
				Verbs:        []string{"get"},
				Target:       api.RBACTarget{Resource: &api.RBACResourceTarget{Resource: "pods"}},
				Namespace:    &api.RBACNamespace{Argument: "namespace"},
				ResourceName: &api.RBACResourceName{Argument: "name"},
			},
			api.RBACRequirement{
				Verbs: []string{"get", "create"},
				Target: api.RBACTarget{Resource: &api.RBACResourceTarget{
					Resource:    "pods",
					Subresource: "exec",
				}},
				Namespace:    &api.RBACNamespace{Argument: "namespace"},
				ResourceName: &api.RBACResourceName{Argument: "name"},
			},
		), Handler: podsExec},
		{Tool: api.Tool{
			Name:        "pods_log",
			Description: "Get the logs of a Kubernetes Pod in the current or provided namespace with the provided name",
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"namespace": {
						Type:        "string",
						Description: "Namespace to get the Pod logs from",
					},
					"name": {
						Type:        "string",
						Description: "Name of the Pod to get the logs from",
					},
					"container": {
						Type:        "string",
						Description: "Name of the Pod container to get the logs from (Optional)",
					},
					"tail": {
						Type:        "integer",
						Description: "Number of lines from the end of the logs when from and to are omitted (default: 100)",
						Default:     api.ToRawMessage(kubernetes.DefaultTailLines),
						Minimum:     ptr.To(float64(0)),
					},
					"previous": {
						Type:        "boolean",
						Description: "Return previous terminated container logs (Optional)",
					},
					"from": {
						Type:        "string",
						Description: "Inclusive RFC3339 start of a retained log window. Requires to, namespace, and container. Reads up to 64 KiB plus one truncation-check byte from the start rounded down to a second.",
					},
					"to": {
						Type:        "string",
						Description: "Exclusive RFC3339 end of the returned log window, at most one hour after from.",
					},
				},
				Required: []string{"name"},
				DependentRequired: map[string][]string{
					"from": {"to", "namespace", "container"},
					"to":   {"from", "namespace", "container"},
				},
			},
			Annotations: api.ToolAnnotations{
				Title:           "Pods: Log",
				ReadOnlyHint:    ptr.To(true),
				DestructiveHint: ptr.To(false),
				OpenWorldHint:   ptr.To(true),
			},
		}, RBAC: api.RBACBounded(
			api.RBACRequirement{
				Verbs:        []string{"get"},
				Target:       api.RBACTarget{Resource: &api.RBACResourceTarget{Resource: "pods"}},
				Namespace:    &api.RBACNamespace{Argument: "namespace"},
				ResourceName: &api.RBACResourceName{Argument: "name"},
			},
			api.RBACRequirement{
				Verbs: []string{"get"},
				Target: api.RBACTarget{Resource: &api.RBACResourceTarget{
					Resource:    "pods",
					Subresource: "log",
				}},
				Namespace:    &api.RBACNamespace{Argument: "namespace"},
				ResourceName: &api.RBACResourceName{Argument: "name"},
			},
		), Handler: podsLog},
		{Tool: api.Tool{
			Name:        "pods_run",
			Description: "Run a Kubernetes Pod in the current or provided namespace with the provided container image and optional name",
			InputSchema: &jsonschema.Schema{
				Type: "object",
				Properties: map[string]*jsonschema.Schema{
					"namespace": {
						Type:        "string",
						Description: "Namespace to run the Pod in",
					},
					"name": {
						Type:        "string",
						Description: "Name of the Pod (Optional, random name if not provided)",
					},
					"image": {
						Type:        "string",
						Description: "Container Image to run in the Pod",
					},
					"port": {
						Type:        "number",
						Description: "TCP/IP port to expose from the Pod container (Optional, no port exposed if not provided)",
					},
				},
				Required: []string{"image"},
			},
			Annotations: api.ToolAnnotations{
				Title:           "Pods: Run",
				DestructiveHint: ptr.To(false),
				OpenWorldHint:   ptr.To(true),
			},
		}, RBAC: api.RBACBounded(
			api.RBACRequirement{
				Verbs:     []string{"create", "patch"},
				Target:    api.RBACTarget{Resource: &api.RBACResourceTarget{Resource: "pods"}},
				Namespace: &api.RBACNamespace{Argument: "namespace"},
			},
			api.RBACRequirement{
				Verbs:     []string{"create", "patch"},
				Target:    api.RBACTarget{Resource: &api.RBACResourceTarget{Resource: "services"}},
				Namespace: &api.RBACNamespace{Argument: "namespace"},
			},
			api.RBACRequirement{
				Verbs: []string{"create", "patch"},
				Target: api.RBACTarget{Resource: &api.RBACResourceTarget{
					APIGroup: "route.openshift.io",
					Resource: "routes",
				}},
				Namespace: &api.RBACNamespace{Argument: "namespace"},
			},
		), Handler: podsRun},
	}
}

func podsListInAllNamespaces(params api.ToolHandlerParams) (*api.ToolCallResult, error) {
	p := api.WrapParams(params)
	resourceListOptions := api.ListOptions{
		AsTable: params.ListOutput.AsTable(),
	}
	resourceListOptions.LabelSelector = p.OptionalString("labelSelector", "")
	resourceListOptions.FieldSelector = p.OptionalString("fieldSelector", "")
	if err := ApplyListPage(p, &resourceListOptions.ListOptions); err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to list pods in all namespaces: %w", err)), nil
	}
	ret, err := kubernetes.NewCore(params).PodsListInAllNamespaces(params, resourceListOptions)
	if err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to list pods in all namespaces: %w", ListErr(err))), nil
	}
	printed, err := params.ListOutput.PrintObjStructured(ret)
	if err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to render pods: %w", err)), nil
	}
	text, structured := WithListPage(printed.Text, tableAppStructured(ret, printed.Structured), ret)
	return api.NewToolCallResultFull(text, structured, nil), nil
}

func podsListInNamespace(params api.ToolHandlerParams) (*api.ToolCallResult, error) {
	p := api.WrapParams(params)
	ns := p.RequiredString("namespace")
	resourceListOptions := api.ListOptions{
		AsTable: params.ListOutput.AsTable(),
	}
	resourceListOptions.LabelSelector = p.OptionalString("labelSelector", "")
	resourceListOptions.FieldSelector = p.OptionalString("fieldSelector", "")
	if err := ApplyListPage(p, &resourceListOptions.ListOptions); err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to list pods in namespace: %w", err)), nil
	}
	ret, err := kubernetes.NewCore(params).PodsListInNamespace(params, ns, resourceListOptions)
	if err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to list pods in namespace %s: %w", ns, ListErr(err))), nil
	}
	printed, err := params.ListOutput.PrintObjStructured(ret)
	if err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to render pods: %w", err)), nil
	}
	text, structured := WithListPage(printed.Text, tableAppStructured(ret, printed.Structured), ret)
	return api.NewToolCallResultFull(text, structured, nil), nil
}

func podsGet(params api.ToolHandlerParams) (*api.ToolCallResult, error) {
	p := api.WrapParams(params)
	ns := p.OptionalString("namespace", "")
	name := p.RequiredString("name")
	if err := p.Err(); err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to get pod: %w", err)), nil
	}
	ret, err := kubernetes.NewCore(params).PodsGet(params, ns, name)
	if err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to get pod %s in namespace %s: %w", name, ns, err)), nil
	}
	printed, err := output.Yaml.PrintObjStructured(ret)
	if err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to render pod: %w", err)), nil
	}
	return api.NewToolCallResultFull(printed.Text, printed.Structured, nil), nil
}

func podsDelete(params api.ToolHandlerParams) (*api.ToolCallResult, error) {
	p := api.WrapParams(params)
	ns := p.OptionalString("namespace", "")
	name := p.RequiredString("name")
	if err := p.Err(); err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to delete pod: %w", err)), nil
	}
	ret, err := kubernetes.NewCore(params).PodsDelete(params, ns, name)
	if err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to delete pod %s in namespace %s: %w", name, ns, err)), nil
	}
	return api.NewToolCallResult(ret, err), nil
}

func podsTop(params api.ToolHandlerParams) (*api.ToolCallResult, error) {
	p := api.WrapParams(params)
	podsTopOptions := api.PodsTopOptions{
		AllNamespaces: p.OptionalBool("all_namespaces", true),
		Namespace:     p.OptionalString("namespace", ""),
		Name:          p.OptionalString("name", ""),
	}
	podsTopOptions.LabelSelector = p.OptionalString("label_selector", "")
	if err := ApplyListPage(p, &podsTopOptions.ListOptions); err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to get pods top: %w", err)), nil
	}
	ret, err := kubernetes.NewCore(params).PodsTop(params, podsTopOptions)
	if err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to get pods top: %w", ListErr(err))), nil
	}
	buf := new(bytes.Buffer)
	printer := metricsutil.NewTopCmdPrinter(buf, true)
	err = printer.PrintPodMetrics(ret.Items, true, true, false, "", true)
	if err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to get pods top: %w", err)), nil
	}
	items := make([]map[string]any, 0, len(ret.Items))
	for _, pod := range ret.Items {
		cpu := resource.NewQuantity(0, resource.DecimalSI)
		memory := resource.NewQuantity(0, resource.BinarySI)
		for _, container := range pod.Containers {
			cpu.Add(*container.Usage.Cpu())
			memory.Add(*container.Usage.Memory())
		}
		items = append(items, map[string]any{
			"Namespace": pod.Namespace,
			"Name":      pod.Name,
			"CPU":       cpu.String(),
			"Memory":    memory.String(),
		})
	}
	text, structured := WithListPage(buf.String(), map[string]any{"columns": []string{"Namespace", "Name", "CPU", "Memory"}, "items": items}, ret)
	return api.NewToolCallResultFull(text, structured, nil), nil
}

func podsExec(params api.ToolHandlerParams) (*api.ToolCallResult, error) {
	p := api.WrapParams(params)
	ns := p.OptionalString("namespace", "")
	name := p.RequiredString("name")
	container := p.OptionalString("container", "")
	if err := p.Err(); err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to exec in pod: %w", err)), nil
	}
	cmdSlice, ok := params.GetArguments()["command"].([]interface{})
	if !ok {
		return api.NewToolCallResult("", errors.New("failed to exec in pod: command parameter must be an array of strings")), nil
	}
	command := make([]string, 0, len(cmdSlice))
	for _, cmd := range cmdSlice {
		s, ok := cmd.(string)
		if !ok {
			return api.NewToolCallResult("", errors.New("failed to exec in pod: command parameter must be an array of strings")), nil
		}
		command = append(command, s)
	}
	stdout, stderr, err := kubernetes.NewCore(params).PodsExec(params, params.Config, ns, name, container, command)
	if err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to exec in pod %s in namespace %s: %w", name, ns, err)), nil
	}

	// Prefer stdout, fallback to stderr, or indicate no output
	ret := stdout
	if ret == "" && stderr != "" {
		ret = stderr
	}
	if ret == "" {
		ret = fmt.Sprintf("The executed command in pod %s in namespace %s has not produced any output", name, ns)
	}
	return api.NewToolCallResult(ret, nil), nil
}

var logWindowTime = regexp.MustCompile(`^\d{4}-\d{2}-\d{2}T\d{2}:[0-5]\d:[0-5]\d(\.\d{1,9})?(Z|[+-]([01]\d|2[0-3]):[0-5]\d)$`)

func podsLog(params api.ToolHandlerParams) (*api.ToolCallResult, error) {
	p := api.WrapParams(params)
	ns := p.OptionalString("namespace", "")
	name := p.RequiredString("name")
	container := p.OptionalString("container", "")
	previousBool := p.OptionalBool("previous", false)
	tailInt := p.OptionalInt64("tail", 0)
	from := p.OptionalString("from", "")
	to := p.OptionalString("to", "")
	if err := p.Err(); err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to get pod log: %w", err)), nil
	}
	cluster := kubernetes.NewCore(params)
	var ret string
	var err error
	_, hasFrom := params.GetArguments()["from"]
	_, hasTo := params.GetArguments()["to"]
	if hasFrom || hasTo {
		start, startErr := time.Parse(time.RFC3339Nano, from)
		end, endErr := time.Parse(time.RFC3339Nano, to)
		if startErr != nil || endErr != nil || !logWindowTime.MatchString(from) || !logWindowTime.MatchString(to) {
			return api.NewToolCallResult("", errors.New("failed to get pod log: both from and to must be RFC3339 timestamps")), nil
		}
		ret, err = cluster.PodsLogWindow(params.Context, ns, name, container, previousBool, start, end)
	} else {
		ret, err = cluster.PodsLog(params.Context, ns, name, container, previousBool, tailInt)
	}
	if err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to get pod %s log in namespace %s: %w", name, ns, err)), nil
	} else if ret == "" {
		ret = fmt.Sprintf("The pod %s in namespace %s has not logged any message yet", name, ns)
	}
	return api.NewToolCallResult(ret, err), nil
}

func podsRun(params api.ToolHandlerParams) (*api.ToolCallResult, error) {
	p := api.WrapParams(params)
	ns := p.OptionalString("namespace", "")
	name := p.OptionalString("name", "")
	image := p.RequiredString("image")
	portValue := p.OptionalInt64("port", 0)
	if err := p.Err(); err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to run pod: %w", err)), nil
	}
	// 0 (or no port) exposes nothing; anything else must be a valid TCP port, checked
	// before the conversion to int32 so large values cannot wrap into range.
	if portValue < 0 || portValue > 65535 {
		return api.NewToolCallResult("", fmt.Errorf("failed to run pod: port must be between 1 and 65535, got %d", portValue)), nil
	}
	port := int32(portValue)
	resources, err := kubernetes.NewCore(params).PodsRun(params, ns, name, image, port)
	if err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to run pod %s in namespace %s: %w", name, ns, err)), nil
	}
	marshalledYaml, err := output.MarshalYaml(resources)
	if err != nil {
		err = fmt.Errorf("failed to run pod: %w", err)
	}
	return api.NewToolCallResult("# The following resources (YAML) have been created or updated successfully\n"+marshalledYaml, err), nil
}
