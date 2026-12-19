package kubernetes

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"sync"
	"time"

	v1 "k8s.io/api/core/v1"
	apierrors "k8s.io/apimachinery/pkg/api/errors"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/apis/meta/v1/unstructured"
	"k8s.io/apimachinery/pkg/fields"
	labelutil "k8s.io/apimachinery/pkg/labels"
	"k8s.io/apimachinery/pkg/runtime"
	"k8s.io/apimachinery/pkg/runtime/schema"
	"k8s.io/apimachinery/pkg/util/intstr"
	"k8s.io/apimachinery/pkg/util/rand"
	"k8s.io/apimachinery/pkg/util/validation"
	"k8s.io/client-go/tools/remotecommand"
	"k8s.io/metrics/pkg/apis/metrics"
	metricsv1beta1api "k8s.io/metrics/pkg/apis/metrics/v1beta1"
	"k8s.io/streaming/pkg/httpstream"
	"k8s.io/utils/ptr"

	"github.com/containers/kubernetes-mcp-server/pkg/api"
	"github.com/containers/kubernetes-mcp-server/pkg/config"
	"github.com/containers/kubernetes-mcp-server/pkg/version"
)

// backendExecTruncationNotice is appended to pods_exec output when stdout and
// stderr together reach max_backend_response_bytes.
const backendExecTruncationNotice = "\n[truncated: max_backend_response_bytes]\n"

// DefaultTailLines is the default number of lines to retrieve from the end of the logs
const DefaultTailLines = int64(100)

// DefaultContainerAnnotation is the annotation key used by kubectl to specify the default container
// for operations like logs and exec in multi-container pods (KEP-2227).
const DefaultContainerAnnotation = "kubectl.kubernetes.io/default-container"

// resolveContainer returns the container name to use when no explicit container is provided.
// It follows the KEP-2227 resolution order:
//  1. If container is explicitly specified, use it.
//  2. If the pod has a single container, use it.
//  3. If the kubectl.kubernetes.io/default-container annotation is set, use it.
//  4. Fall back to the first container in the pod spec.
func resolveContainer(pod *v1.Pod, container string) string {
	if container != "" {
		return container
	}
	if len(pod.Spec.Containers) == 1 {
		return pod.Spec.Containers[0].Name
	}
	if pod.Annotations != nil {
		if defaultContainer, exists := pod.Annotations[DefaultContainerAnnotation]; exists && defaultContainer != "" {
			return defaultContainer
		}
	}
	if len(pod.Spec.Containers) > 0 {
		return pod.Spec.Containers[0].Name
	}
	return ""
}

func (c *Core) PodsListInAllNamespaces(ctx context.Context, options api.ListOptions) (runtime.Unstructured, error) {
	return c.ResourcesList(ctx, &schema.GroupVersionKind{
		Group: "", Version: "v1", Kind: "Pod",
	}, "", options)
}

func (c *Core) PodsListInNamespace(ctx context.Context, namespace string, options api.ListOptions) (runtime.Unstructured, error) {
	return c.ResourcesList(ctx, &schema.GroupVersionKind{
		Group: "", Version: "v1", Kind: "Pod",
	}, namespace, options)
}

func (c *Core) PodsGet(ctx context.Context, namespace, name string) (*unstructured.Unstructured, error) {
	return c.ResourcesGet(ctx, &schema.GroupVersionKind{
		Group: "", Version: "v1", Kind: "Pod",
	}, c.NamespaceOrDefault(namespace), name)
}

func (c *Core) PodsDelete(ctx context.Context, namespace, name string) (string, error) {
	namespace = c.NamespaceOrDefault(namespace)
	pod, err := c.ResourcesGet(ctx, &schema.GroupVersionKind{Group: "", Version: "v1", Kind: "Pod"}, namespace, name)
	if err != nil {
		return "", err
	}

	isManaged := pod.GetLabels()[AppKubernetesManagedBy] == version.BinaryName
	managedLabelSelector := labelutil.Set{
		AppKubernetesManagedBy: version.BinaryName,
		AppKubernetesName:      pod.GetLabels()[AppKubernetesName],
	}.AsSelector()

	// Delete managed service
	if isManaged {
		services := c.CoreV1().Services(namespace)
		if sl, _ := services.List(ctx, metav1.ListOptions{
			LabelSelector: managedLabelSelector.String(),
		}); sl != nil {
			for _, svc := range sl.Items {
				_ = services.Delete(ctx, svc.Name, metav1.DeleteOptions{})
			}
		}
	}

	// Delete managed Route
	if isManaged && c.supportsGroupVersion("route.openshift.io/v1") {
		routeResources := c.DynamicClient().
			Resource(schema.GroupVersionResource{Group: "route.openshift.io", Version: "v1", Resource: "routes"}).
			Namespace(namespace)
		if rl, _ := routeResources.List(ctx, metav1.ListOptions{
			LabelSelector: managedLabelSelector.String(),
		}); rl != nil {
			for _, route := range rl.Items {
				_ = routeResources.Delete(ctx, route.GetName(), metav1.DeleteOptions{})
			}
		}

	}
	return "Pod deleted successfully",
		c.ResourcesDelete(ctx, &schema.GroupVersionKind{Group: "", Version: "v1", Kind: "Pod"}, namespace, name, nil)
}

func (c *Core) PodsLog(ctx context.Context, namespace, name, container string, previous bool, tail int64) (string, error) {
	return c.PodsLogLimited(ctx, namespace, name, container, previous, tail, 0)
}

// PodsLogLimited reads at most maxBytes of the log body. maxBytes <= 0 does
// not add a limit; the cluster client still applies max_backend_response_bytes.
func (c *Core) PodsLogLimited(ctx context.Context, namespace, name, container string, previous bool, tail, maxBytes int64) (string, error) {
	namespace = c.NamespaceOrDefault(namespace)
	pods := c.CoreV1().Pods(namespace)

	if container == "" {
		pod, err := pods.Get(ctx, name, metav1.GetOptions{})
		if err != nil {
			return "", err
		}
		container = resolveContainer(pod, "")
	}

	logOptions := &v1.PodLogOptions{
		Container: container,
		Previous:  previous,
	}

	// Only set tailLines if a value is provided (non-zero)
	if tail > 0 {
		logOptions.TailLines = &tail
	} else {
		// Default to DefaultTailLines lines when not specified
		logOptions.TailLines = ptr.To(DefaultTailLines)
	}

	req := pods.GetLogs(name, logOptions)
	if maxBytes <= 0 {
		res := req.Do(ctx)
		if res.Error() != nil {
			return "", res.Error()
		}
		rawData, err := res.Raw()
		if err != nil {
			return "", err
		}
		return string(rawData), nil
	}
	stream, err := req.Stream(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = stream.Close() }()
	raw, err := io.ReadAll(io.LimitReader(stream, maxBytes))
	if err != nil {
		return "", err
	}
	return string(raw), nil
}

// PodsLogWindow returns retained log records in [from, to), within a fixed read budget.
func (c *Core) PodsLogWindow(ctx context.Context, namespace, name, container string, previous bool, from, to time.Time) (string, error) {
	const maxBytes = 64 << 10
	if len(validation.IsDNS1123Label(namespace)) != 0 ||
		len(validation.IsDNS1123Subdomain(name)) != 0 ||
		len(validation.IsDNS1123Label(container)) != 0 {
		return "", errors.New("a valid namespace, pod name, and container are required for a log window")
	}
	if !from.Before(to) || to.Sub(from) > time.Hour {
		return "", errors.New("log window must be positive and at most one hour")
	}

	ctx, cancel := context.WithTimeout(ctx, 10*time.Second)
	defer cancel()
	// Kubernetes 1.23 forwards sinceTime to the kubelet at whole-second precision.
	// Filter both exact bounds below; records before from can consume the read budget.
	since := metav1.NewTime(from.Truncate(time.Second))
	stream, err := c.CoreV1().Pods(namespace).GetLogs(name, &v1.PodLogOptions{
		Container:  container,
		Previous:   previous,
		Timestamps: true,
		SinceTime:  &since,
		LimitBytes: ptr.To(int64(maxBytes + 1)),
	}).Stream(ctx)
	if err != nil {
		return "", err
	}
	defer func() { _ = stream.Close() }()

	raw, err := ReadLimited(stream, maxBytes)
	truncated := IsResponseTooLarge(err)
	if err != nil && !truncated {
		return "", err
	}
	// A byte cap can cut a line. At clean EOF a final record may lack a newline.
	if truncated && len(raw) > 0 && raw[len(raw)-1] != '\n' {
		raw = raw[:bytes.LastIndexByte(raw, '\n')+1]
	}

	header := "[coverage: retained pod logs only; completeness not guaranteed]\n"
	if truncated {
		header += "[truncated: log read byte limit]\n"
	}
	limit := api.ResultLimit(ctx)
	if limit > 0 && int64(len(header)) > limit {
		return api.ResultTruncationNotice, nil
	}
	var result strings.Builder
	result.WriteString(header)
	for line := range bytes.Lines(raw) {
		stamp, _, found := bytes.Cut(line, []byte{' '})
		t, err := time.Parse(time.RFC3339Nano, string(stamp))
		if !found || err != nil {
			return "", errors.New("Kubernetes returned a log record without a valid timestamp")
		}
		if !t.Before(from) && t.Before(to) {
			if limit > 0 && int64(result.Len()+len(line)) > limit {
				return result.String() + api.ResultTruncationNotice, nil
			}
			result.Write(line)
		}
	}
	return result.String(), nil
}

func (c *Core) PodsRun(ctx context.Context, namespace, name, image string, port int32) ([]*unstructured.Unstructured, error) {
	if name == "" {
		name = version.BinaryName + "-run-" + rand.String(5)
	}
	labels := map[string]string{
		AppKubernetesName:      name,
		AppKubernetesComponent: name,
		AppKubernetesManagedBy: version.BinaryName,
		AppKubernetesPartOf:    version.BinaryName + "-run-sandbox",
	}
	// NewPod
	var resources []any
	pod := &v1.Pod{
		TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Pod"},
		ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: c.NamespaceOrDefault(namespace), Labels: labels},
		Spec: v1.PodSpec{Containers: []v1.Container{{
			Name:            name,
			Image:           image,
			ImagePullPolicy: v1.PullAlways,
		}}},
	}
	resources = append(resources, pod)
	if port > 0 {
		pod.Spec.Containers[0].Ports = []v1.ContainerPort{{ContainerPort: port}}
		resources = append(resources, &v1.Service{
			TypeMeta:   metav1.TypeMeta{APIVersion: "v1", Kind: "Service"},
			ObjectMeta: metav1.ObjectMeta{Name: name, Namespace: c.NamespaceOrDefault(namespace), Labels: labels},
			Spec: v1.ServiceSpec{
				Selector: labels,
				Type:     v1.ServiceTypeClusterIP,
				Ports:    []v1.ServicePort{{Port: port, TargetPort: intstr.FromInt32(port)}},
			},
		})
	}
	if port > 0 && c.supportsGroupVersion("route.openshift.io/v1") {
		resources = append(resources, &unstructured.Unstructured{
			Object: map[string]interface{}{
				"apiVersion": "route.openshift.io/v1",
				"kind":       "Route",
				"metadata": map[string]interface{}{
					"name":      name,
					"namespace": c.NamespaceOrDefault(namespace),
					"labels":    labels,
				},
				"spec": map[string]interface{}{
					"to": map[string]interface{}{
						"kind":   "Service",
						"name":   name,
						"weight": 100,
					},
					"port": map[string]interface{}{
						"targetPort": intstr.FromInt32(port),
					},
					"tls": map[string]interface{}{
						"termination":                   "edge",
						"insecureEdgeTerminationPolicy": "Redirect",
					},
				},
			},
		})

	}

	// Convert the objects to Unstructured and reuse resourcesCreateOrUpdate functionality
	converter := runtime.DefaultUnstructuredConverter
	var toCreate []*unstructured.Unstructured
	for _, obj := range resources {
		m, err := converter.ToUnstructured(obj)
		if err != nil {
			return nil, err
		}
		u := &unstructured.Unstructured{}
		if err = converter.FromUnstructured(m, u); err != nil {
			return nil, err
		}
		toCreate = append(toCreate, u)
	}
	return c.resourcesCreateOrUpdate(ctx, toCreate)
}

func (c *Core) PodsTop(ctx context.Context, options api.PodsTopOptions) (*metrics.PodMetricsList, error) {
	// When enable_target_compatibility_tool_filters is enabled (the default),
	// TargetCompatibilityFilters also omit the pods_top tool if this API is absent.
	if !c.supportsGroupVersion(PodMetricsGVK.GroupVersion().String()) {
		return nil, errors.New("metrics API is not available")
	}
	namespace := options.Namespace
	if options.AllNamespaces && namespace == "" {
		namespace = ""
	} else {
		namespace = c.NamespaceOrDefault(namespace)
	}
	var err error
	versionedMetrics := &metricsv1beta1api.PodMetricsList{}
	if options.Name != "" && namespace != "" {
		m, err := c.MetricsV1beta1Client().PodMetricses(namespace).Get(ctx, options.Name, metav1.GetOptions{})
		if err != nil {
			return nil, fmt.Errorf("failed to get metrics for pod %s/%s: %w", namespace, options.Name, err)
		}
		versionedMetrics.Items = []metricsv1beta1api.PodMetrics{*m}
	} else if options.Name != "" {
		// All namespaces: list the pods with this name; the label selector applies only without a name.
		listOptions := options.ListOptions
		listOptions.LabelSelector = ""
		listOptions.FieldSelector = fields.OneTermEqualSelector("metadata.name", options.Name).String()
		versionedMetrics, err = c.MetricsV1beta1Client().PodMetricses("").List(ctx, listOptions)
		if err != nil {
			return nil, fmt.Errorf("failed to get metrics for pod %s: %w", options.Name, err)
		}
		// Keep exact matches only, in case a metrics API ignores the field selector.
		matched := make([]metricsv1beta1api.PodMetrics, 0, len(versionedMetrics.Items))
		for _, m := range versionedMetrics.Items {
			if m.Name == options.Name {
				matched = append(matched, m)
			}
		}
		if len(matched) == 0 {
			return nil, fmt.Errorf("failed to get metrics for pod %s: %w", options.Name,
				apierrors.NewNotFound(metricsv1beta1api.Resource("pods"), options.Name))
		}
		versionedMetrics.Items = matched
	} else {
		versionedMetrics, err = c.MetricsV1beta1Client().PodMetricses(namespace).List(ctx, options.ListOptions)
		if err != nil {
			return nil, fmt.Errorf("failed to list pod metrics in namespace %s: %w", namespace, err)
		}
	}
	convertedMetrics := &metrics.PodMetricsList{}
	return convertedMetrics, metricsv1beta1api.Convert_v1beta1_PodMetricsList_To_metrics_PodMetricsList(versionedMetrics, convertedMetrics, nil)
}

func (c *Core) PodsExec(ctx context.Context, cfg *config.Config, namespace, name, container string, command []string) (string, string, error) {
	// Unreachable today: pods_exec passes params.Config, which the server sets
	// on every handler. The error is defense against a future caller that omits it.
	limit, err := BackendLimit(cfg)
	if err != nil {
		return "", "", err
	}
	namespace = c.NamespaceOrDefault(namespace)
	pods := c.CoreV1().Pods(namespace)
	pod, err := pods.Get(ctx, name, metav1.GetOptions{})
	if err != nil {
		return "", "", err
	}
	// https://github.com/kubernetes/kubectl/blob/5366de04e168bcbc11f5e340d131a9ca8b7d0df4/pkg/cmd/exec/exec.go#L350-L352
	if pod.Status.Phase == v1.PodSucceeded || pod.Status.Phase == v1.PodFailed {
		return "", "", fmt.Errorf("cannot exec into a container in a completed pod; current phase is %s", pod.Status.Phase)
	}
	container = resolveContainer(pod, container)
	podExecOptions := &v1.PodExecOptions{
		Container: container,
		Command:   command,
		Stdout:    true,
		Stderr:    true,
	}
	// Compute URL
	// https://github.com/kubernetes/kubectl/blob/5366de04e168bcbc11f5e340d131a9ca8b7d0df4/pkg/cmd/exec/exec.go#L382-L397
	execRequest := c.CoreV1().RESTClient().
		Post().
		Resource("pods").
		Namespace(namespace).
		Name(name).
		SubResource("exec")
	execRequest.VersionedParams(podExecOptions, ParameterCodec)
	restConfig, err := c.ToRESTConfig()
	if err != nil {
		return "", "", err
	}
	spdyExec, err := remotecommand.NewSPDYExecutor(restConfig, "POST", execRequest.URL())
	if err != nil {
		return "", "", err
	}
	webSocketExec, err := remotecommand.NewWebSocketExecutor(restConfig, "GET", execRequest.URL().String())
	if err != nil {
		return "", "", err
	}
	executor, err := remotecommand.NewFallbackExecutor(webSocketExec, spdyExec, func(err error) bool {
		return httpstream.IsUpgradeFailure(err) || httpstream.IsHTTPSProxyError(err)
	})
	if err != nil {
		return "", "", err
	}
	execCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	out := newExecOutput(limit, cancel)
	err = executor.StreamWithContext(execCtx, remotecommand.StreamOptions{
		Stdout: out.stdoutWriter(), Stderr: out.stderrWriter(), Tty: false,
	})
	return out.finish(err)
}

// execOutput counts stdout and stderr against one limit. The next byte past
// the limit cancels the exec and keeps the bytes already stored.
type execOutput struct {
	stdout    bytes.Buffer
	stderr    bytes.Buffer
	limit     int64
	used      int64
	truncated bool
	cancel    context.CancelFunc
	mu        sync.Mutex
}

func newExecOutput(limit int64, cancel context.CancelFunc) *execOutput {
	return &execOutput{limit: limit, cancel: cancel}
}

func (o *execOutput) stdoutWriter() io.Writer { return execStream{out: o, buf: &o.stdout} }
func (o *execOutput) stderrWriter() io.Writer { return execStream{out: o, buf: &o.stderr} }

type execStream struct {
	out *execOutput
	buf *bytes.Buffer
}

func (s execStream) Write(p []byte) (int, error) {
	s.out.mu.Lock()
	defer s.out.mu.Unlock()
	if s.out.limit <= 0 || s.out.truncated {
		if s.out.truncated {
			return len(p), nil
		}
		return s.buf.Write(p)
	}
	room := s.out.limit - s.out.used
	if room < 0 {
		room = 0
	}
	if int64(len(p)) > room {
		if room > 0 {
			if _, err := s.buf.Write(p[:room]); err != nil {
				return 0, err
			}
			s.out.used += room
		}
		s.out.truncated = true
		if s.out.cancel != nil {
			s.out.cancel()
		}
		return len(p), nil
	}
	n, err := s.buf.Write(p)
	s.out.used += int64(n)
	return n, err
}

func (o *execOutput) finish(err error) (string, string, error) {
	o.mu.Lock()
	defer o.mu.Unlock()
	// StreamWithContext selects between ctx.Done() and the exec error stream.
	// Once the cap has been hit, either result is this cut: keep the prefix.
	if o.truncated {
		if o.stdout.Len() > 0 {
			_, _ = o.stdout.WriteString(backendExecTruncationNotice)
		} else {
			_, _ = o.stderr.WriteString(backendExecTruncationNotice)
		}
		return o.stdout.String(), o.stderr.String(), nil
	}
	if err != nil {
		return "", "", err
	}
	return o.stdout.String(), o.stderr.String(), nil
}
