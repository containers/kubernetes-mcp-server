package logs

import (
	"errors"
	"fmt"
	"slices"
	"time"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/backend"
	"github.com/containers/kubernetes-mcp-server/pkg/klogutil"
	"github.com/containers/kubernetes-mcp-server/pkg/kubernetes"
	"github.com/prometheus/common/model"

	"github.com/containers/kubernetes-mcp-server/pkg/obs/auth"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/instrumentation"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/logs/discovery"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/logs/loki"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/metrics/prometheus"
	"github.com/containers/kubernetes-mcp-server/pkg/obs/openshift"
)

const (
	defaultQueryLookback = 15 * time.Minute
	defaultQueryLimit    = 100
	maxQueryLimit        = 1000
)

func labelNamesHandler(params api.ToolHandlerParams) (*api.ToolCallResult, error) {
	p := api.WrapParams(params)
	startStr := p.OptionalString("start", "")
	endStr := p.OptionalString("end", "")
	if err := p.Err(); err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to list label names: %w", err)), nil
	}

	start, end, err := parseDefaultTimeRange(startStr, endStr)
	if err != nil {
		return api.NewToolCallResult("", err), nil
	}

	client, cleanup, err := getLokiClient(params)
	if err != nil {
		return api.NewToolCallResult("", err), nil
	}
	defer cleanup()

	labels, err := client.LabelNames(params.Context, start, end)
	if err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to list Loki label names: %w", err)), nil
	}

	return api.NewToolCallResultStructured(LabelNamesOutput{Labels: labels}, nil), nil
}

func labelValuesHandler(params api.ToolHandlerParams) (*api.ToolCallResult, error) {
	p := api.WrapParams(params)
	label := p.RequiredString("label")
	startStr := p.OptionalString("start", "")
	endStr := p.OptionalString("end", "")
	if err := p.Err(); err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to list label values: %w", err)), nil
	}

	if label == "" {
		return api.NewToolCallResult("", fmt.Errorf("label parameter is required and must be a string")), nil
	}

	start, end, err := parseDefaultTimeRange(startStr, endStr)
	if err != nil {
		return api.NewToolCallResult("", err), nil
	}

	client, cleanup, err := getLokiClient(params)
	if err != nil {
		return api.NewToolCallResult("", err), nil
	}
	defer cleanup()

	values, err := client.LabelValues(params.Context, label, start, end)
	if err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to list Loki label values: %w", err)), nil
	}

	return api.NewToolCallResultStructured(LabelValuesOutput{Values: values}, nil), nil
}

func queryRangeHandler(params api.ToolHandlerParams) (*api.ToolCallResult, error) {
	p := api.WrapParams(params)
	query := p.RequiredString("query")
	startStr := p.OptionalString("start", "")
	endStr := p.OptionalString("end", "")
	duration := p.OptionalString("duration", "")
	direction := p.OptionalString("direction", "")
	limit := int(p.OptionalInt64("limit", int64(defaultQueryLimit)))
	if err := p.Err(); err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to execute query range: %w", err)), nil
	}

	if query == "" {
		return api.NewToolCallResult("", fmt.Errorf("query parameter is required and must be a string")), nil
	}

	start, end, err := parseQueryTimeRange(startStr, endStr, duration)
	if err != nil {
		return api.NewToolCallResult("", err), nil
	}

	if direction == "" {
		direction = "backward"
	}
	if direction != "backward" && direction != "forward" {
		return api.NewToolCallResult("", fmt.Errorf("direction must be either backward or forward")), nil
	}

	if limit <= 0 {
		limit = defaultQueryLimit
	}
	if limit > maxQueryLimit {
		limit = maxQueryLimit
	}

	client, cleanup, err := getLokiClient(params)
	if err != nil {
		return api.NewToolCallResult("", err), nil
	}
	defer cleanup()

	result, err := client.QueryRange(params.Context, loki.QueryRangeInput{
		Query:     query,
		Start:     start,
		End:       end,
		Limit:     limit,
		Direction: direction,
	})
	if err != nil {
		return api.NewToolCallResult("", fmt.Errorf("failed to execute Loki query_range: %w", err)), nil
	}

	return api.NewToolCallResultStructured(QueryRangeOutput{
		ResultType: result.ResultType,
		Streams:    result.Streams,
	}, nil), nil
}

func listInstancesHandler(params api.ToolHandlerParams) (*api.ToolCallResult, error) {
	cfg := GetConfig(params)
	instances, err := discovery.ListInstances(params.Context, params.DynamicClient(), cfg.Resolver)
	if err != nil {
		return api.NewToolCallResult("", err), nil
	}

	output := make([]LokiInstance, 0, len(instances))
	policy := cfg.backendPolicy(params.Config.RequireTLS.Get())
	for _, instance := range instances {
		url := ""
		if target, err := policy.Resolve(params.Context, instance.Reference()); err == nil {
			url = target.URL()
		} else {
			klogutil.FromContext(params.Context).V(1).Info("Loki instance backend URL rejected",
				"namespace", instance.Namespace, "name", instance.Name, "error", err)
		}
		output = append(output, LokiInstance{
			LokiNamespace: instance.Namespace,
			LokiName:      instance.Name,
			Status:        instance.Status,
			URL:           url,
		})
	}

	result := ListInstancesOutput{Instances: output}
	return api.NewToolCallResultStructured(result, nil), nil
}

func parseDefaultTimeRange(start, end string) (startTime, endTime time.Time, err error) {
	if start == "" && end == "" {
		endTime = time.Now()
		startTime = endTime.Add(-defaultQueryLookback)
		return startTime, endTime, nil
	}
	if (start == "") != (end == "") {
		return time.Time{}, time.Time{}, fmt.Errorf("both start and end must be provided together")
	}

	startTime, err = prometheus.ParseTimestamp(start)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("invalid start time format: %w", err)
	}
	endTime, err = prometheus.ParseTimestamp(end)
	if err != nil {
		return time.Time{}, time.Time{}, fmt.Errorf("invalid end time format: %w", err)
	}
	if startTime.After(endTime) {
		return time.Time{}, time.Time{}, fmt.Errorf("start must be before or equal to end")
	}
	return startTime, endTime, nil
}

func parseQueryTimeRange(startStr, endStr, durationStr string) (start, end time.Time, err error) {
	if startStr != "" || endStr != "" {
		return parseDefaultTimeRange(startStr, endStr)
	}

	dur := defaultQueryLookback
	if durationStr != "" {
		d, parseErr := model.ParseDuration(durationStr)
		if parseErr != nil {
			return time.Time{}, time.Time{}, fmt.Errorf("invalid duration format: %w", parseErr)
		}
		dur = time.Duration(d)
		if dur <= 0 {
			return time.Time{}, time.Time{}, fmt.Errorf("duration must be positive")
		}
	}

	end = time.Now()
	start = end.Add(-dur)
	return start, end, nil
}

func getLokiClient(params api.ToolHandlerParams) (loki.Loader, func(), error) {
	cfg := GetConfig(params)
	if err := cfg.ValidateRequireTLS(params.Config.RequireTLS.Get()); err != nil {
		return nil, nil, err
	}

	target, err := resolveLokiTarget(params)
	if err != nil {
		return nil, nil, err
	}

	tenant := api.WrapParams(params).OptionalString("tenant", "")
	httpClient, err := auth.NewClient(params.Context, params.Config, params.RESTConfig(), cfg.GetAuthMode(), target, loki.RequestTimeout)
	if err != nil {
		return nil, nil, err
	}

	instrumented := *httpClient
	instrumented.Transport = instrumentation.RoundTripper(httpClient.Transport, cfg.ClientMetrics, "loki")
	return loki.NewHTTPLoader(&instrumented, target.URL(), tenant, kubernetes.LiveBackendLimit(params.Config)), httpClient.CloseIdleConnections, nil
}

func resolveLokiTarget(params api.ToolHandlerParams) (backend.Target, error) {
	cfg := GetConfig(params)
	policy := cfg.backendPolicy(params.Config.RequireTLS.Get())
	if cfg.LokiURL != "" {
		return policy.Resolve(params.Context, &backend.URLRef{URL: cfg.LokiURL})
	}

	p := api.WrapParams(params)
	namespace := p.OptionalString("lokiNamespace", "")
	name := p.OptionalString("lokiName", "")

	if namespace != "" || name != "" {
		if namespace == "" || name == "" {
			return backend.Target{}, fmt.Errorf("both lokiNamespace and lokiName must be provided together")
		}

		if err := p.Err(); err != nil {
			return backend.Target{}, err
		}

		if !backend.AllowsAllNamespaces(cfg.AllowedNamespaces) && !slices.Contains(cfg.AllowedNamespaces, namespace) {
			return backend.Target{}, fmt.Errorf("namespace %q is not in allowed_namespaces for Loki queries (set allowed_namespaces or loki_url)", namespace)
		}

		if cfg.UseRoute && cfg.Resolver == nil {
			return backend.Target{}, errors.New("use_route is enabled but no Route resolver is configured")
		}

		if cfg.Resolver != nil {
			if _, ok := cfg.Resolver.(*openshift.LogsGatewayResolver); !ok {
				return backend.Target{}, errors.New("set loki_url to a trusted HTTPS backend URL when using a custom resolver")
			}
		}

		ref, err := discovery.GetGateway(params.Context, params.DynamicClient(), cfg.Resolver, namespace, name)
		if err != nil {
			return backend.Target{}, err
		}

		return policy.Resolve(params.Context, ref)
	}

	return backend.Target{}, errors.New("loki URL not configured; set loki_url/--loki-url/LOKI_URL or provide lokiNamespace and lokiName")
}
