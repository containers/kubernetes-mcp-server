// Package backend provides destination-bound HTTP clients for authenticated
// non-Kubernetes backends. Policy comes from operator configuration and authorizes
// discovery candidates as credential recipients.
//
// Targets and clients belong to the selected cluster and configuration. Callers
// must rebuild them when that selection or policy changes. Service targets require
// cluster DNS and network connectivity from the MCP server process.
package backend

import (
	"context"
	"fmt"
	"net"
	"net/url"
	"slices"
	"strconv"
	"strings"

	"k8s.io/apimachinery/pkg/util/validation"
)

// Policy authorizes credential recipients using existing backend configuration.
// URL is an explicit backend base URL. A URL candidate must match it exactly
// (apart from origin casing, the default HTTPS port, and a trailing path slash).
//
// Otherwise, AllowedNamespaces delegates trust to Service and Route backends in those
// namespaces. These must be platform-controlled namespaces: anyone controlling
// an eligible Service/workload there may become a credential recipient. A
// standalone "*" or "**" explicitly delegates trust to all namespaces.
type Policy struct {
	URL               string
	AllowedNamespaces []string
	// AllowInsecure permits HTTP and disables HTTPS certificate verification.
	AllowInsecure bool
	// ClusterDomain is the cluster's DNS domain, supplied by trusted configuration.
	// A domain attached to the resolution context takes precedence.
	// It defaults to cluster.local when empty.
	ClusterDomain string
}

type Reference interface {
	resolve(Policy) (*url.URL, error)
}

// URLRef identifies an endpoint that must match the operator-configured URL.
type URLRef struct {
	URL string
}

// ServiceRef identifies a discovered Service in the selected cluster. Its
// namespace is the destination namespace, not necessarily the discovery CR's.
type ServiceRef struct {
	Name      string
	Namespace string
	Port      int
	BasePath  string
	// Scheme defaults to https.
	Scheme string
}

// RouteRef identifies a Route read from the selected cluster. Host must come from
// that Route, whose namespace's writers are trusted to choose the recipient.
type RouteRef struct {
	Namespace string
	Host      string
	BasePath  string
}

// Target is an authorized backend base URL. Its zero value is invalid.
type Target struct {
	base          *url.URL
	allowInsecure bool
}

// URL returns the authorized base URL, suitable for configuring a backend SDK.
func (t Target) URL() string {
	if t.base == nil {
		return ""
	}
	return t.base.String()
}

// Resolve authorizes a typed candidate and returns its destination-bound target.
func (p Policy) Resolve(ctx context.Context, ref Reference) (Target, error) {
	if ref == nil {
		return Target{}, fmt.Errorf("backend reference is required")
	}

	p.ClusterDomain = ClusterDomain(ctx, p.ClusterDomain)
	u, err := ref.resolve(p)
	if err != nil {
		return Target{}, err
	}

	return p.authorizeTarget(u)
}

func (ref *URLRef) resolve(p Policy) (*url.URL, error) {
	if ref == nil {
		return nil, fmt.Errorf("backend URL reference is required")
	}

	if p.URL == "" {
		return nil, fmt.Errorf("backend URL requires an explicitly configured URL policy")
	}

	u, err := parseBaseURL(ref.URL)
	if err != nil {
		return nil, err
	}

	configured, err := parseBaseURL(p.URL)
	if err != nil {
		return nil, fmt.Errorf("invalid configured backend: %w", err)
	}

	if origin(u) != origin(configured) || basePath(u) != basePath(configured) {
		return nil, fmt.Errorf("backend candidate does not match the configured URL")
	}

	return configured, nil
}

func (service *ServiceRef) resolve(p Policy) (*url.URL, error) {
	if service == nil {
		return nil, fmt.Errorf("backend Service reference is required")
	}

	if p.URL != "" {
		return nil, fmt.Errorf("backend has an explicitly configured URL; resolve that URL instead")
	}

	if len(validation.IsDNS1123Label(service.Name)) != 0 || len(validation.IsDNS1123Label(service.Namespace)) != 0 {
		return nil, fmt.Errorf("invalid backend Service name or namespace")
	}

	if err := p.authorizeNamespace(service.Namespace); err != nil {
		return nil, err
	}

	if service.Port < 1 || service.Port > 65535 {
		return nil, fmt.Errorf("backend Service port must be between 1 and 65535")
	}

	domain := p.ClusterDomain
	if domain == "" {
		domain = "cluster.local"
	}

	if len(validation.IsDNS1123Subdomain(domain)) != 0 {
		return nil, fmt.Errorf("invalid cluster DNS domain")
	}

	host := service.Name + "." + service.Namespace + ".svc." + domain

	if service.BasePath != "" && !strings.HasPrefix(service.BasePath, "/") {
		return nil, fmt.Errorf("backend Service base path must start with a slash")
	}

	scheme := service.Scheme
	if scheme == "" {
		scheme = "https"
	}

	if scheme != "http" && scheme != "https" {
		return nil, fmt.Errorf("backend Service scheme must be http or https")
	}

	u := &url.URL{Scheme: scheme, Host: net.JoinHostPort(host, strconv.Itoa(service.Port)), Path: service.BasePath}
	if err := validatePath(u.EscapedPath()); err != nil {
		return nil, err
	}

	return u, nil
}

func (route *RouteRef) resolve(p Policy) (*url.URL, error) {
	if route == nil {
		return nil, fmt.Errorf("backend Route reference is required")
	}

	if p.URL != "" {
		return nil, fmt.Errorf("backend has an explicitly configured URL; resolve that URL instead")
	}

	if err := p.authorizeNamespace(route.Namespace); err != nil {
		return nil, err
	}

	if len(validation.IsDNS1123Subdomain(route.Host)) != 0 {
		return nil, fmt.Errorf("invalid backend Route host")
	}

	if route.BasePath != "" && !strings.HasPrefix(route.BasePath, "/") {
		return nil, fmt.Errorf("backend Route base path must start with a slash")
	}

	u := &url.URL{Scheme: "https", Host: route.Host, Path: route.BasePath}
	if err := validatePath(u.EscapedPath()); err != nil {
		return nil, err
	}

	return u, nil
}

func (p Policy) authorizeNamespace(namespace string) error {
	if len(validation.IsDNS1123Label(namespace)) != 0 {
		return fmt.Errorf("invalid backend namespace")
	}

	if !AllowsAllNamespaces(p.AllowedNamespaces) && !slices.Contains(p.AllowedNamespaces, namespace) {
		return fmt.Errorf("backend namespace %q is not explicitly trusted", namespace)
	}

	return nil
}

func (p Policy) authorizeTarget(u *url.URL) (Target, error) {
	if u.Scheme == "http" && !p.AllowInsecure {
		return Target{}, fmt.Errorf("HTTP backend requires insecure transport permission")
	}

	return Target{base: u, allowInsecure: p.AllowInsecure}, nil
}

// ValidateConfiguredURL checks a configured backend base URL using the same
// structural rules as target resolution. It does not authorize transport settings
// or perform network requests. Callers may skip it for unset optional URLs.
func ValidateConfiguredURL(raw string) error {
	_, err := parseBaseURL(raw)
	return err
}

func parseBaseURL(raw string) (*url.URL, error) {
	u, err := url.Parse(raw)
	if err != nil {
		// Keep userinfo out of errors: url.Parse can include it in its error text.
		return nil, fmt.Errorf("invalid backend URL")
	}

	if (u.Scheme != "https" && u.Scheme != "http") || u.Hostname() == "" || u.Opaque != "" || u.User != nil ||
		u.RawQuery != "" || u.ForceQuery || u.Fragment != "" || strings.Contains(raw, "#") {
		return nil, fmt.Errorf("backend must be an absolute HTTP(S) URL without userinfo, query, or fragment")
	}

	if strings.HasSuffix(u.Host, ":") {
		return nil, fmt.Errorf("backend URL has an empty port")
	}

	if port := u.Port(); port != "" {
		n, err := strconv.Atoi(port)
		if err != nil || n < 1 || n > 65535 {
			return nil, fmt.Errorf("backend URL has an invalid port")
		}
	}

	if net.ParseIP(u.Hostname()) == nil && len(validation.IsDNS1123Subdomain(strings.ToLower(u.Hostname()))) != 0 {
		return nil, fmt.Errorf("backend URL has an invalid hostname")
	}

	if err := validatePath(u.EscapedPath()); err != nil {
		return nil, err
	}

	return u, nil
}

func origin(u *url.URL) string {
	port := u.Port()
	if port == "" {
		port = "443"
		if u.Scheme == "http" {
			port = "80"
		}
	}

	return u.Scheme + "://" + net.JoinHostPort(strings.ToLower(u.Hostname()), port)
}

func basePath(u *url.URL) string {
	return strings.TrimRight(u.Path, "/")
}

// validatePath rejects ambiguous routing, including traversal and nested escaping
// that a proxy and backend might decode differently.
func validatePath(path string) error {
	for range 8 {
		if strings.ContainsAny(path, "\\\r\n\x00") || strings.Contains(path, "//") {
			return fmt.Errorf("backend path contains ambiguous separators")
		}

		for _, segment := range strings.Split(path, "/") {
			if segment == "." || segment == ".." {
				return fmt.Errorf("backend path contains traversal")
			}
		}

		if !strings.Contains(path, "%") {
			return nil
		}

		decoded, err := url.PathUnescape(path)
		if err != nil {
			return fmt.Errorf("backend path has invalid escaping")
		}

		path = decoded
	}

	return fmt.Errorf("backend path has excessive escaping")
}
