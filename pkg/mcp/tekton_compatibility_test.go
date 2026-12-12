package mcp

import (
	"net/http"
	"strings"

	"github.com/containers/kubernetes-mcp-server/internal/test"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	clientcmdapi "k8s.io/client-go/tools/clientcmd/api"
)

func (s *ToolsetsSuite) TestTektonStartupToolAvailability() {
	allTools := []string{
		"tekton_pipeline_start",
		"tekton_pipelinerun_lifecycle",
		"tekton_pipelinerun_logs",
		"tekton_pipelinerun_diagnose",
		"tekton_task_start",
		"tekton_taskrun_restart",
		"tekton_taskrun_logs",
	}
	runTools := []string{
		"tekton_pipelinerun_lifecycle",
		"tekton_pipelinerun_logs",
		"tekton_pipelinerun_diagnose",
		"tekton_taskrun_restart",
		"tekton_taskrun_logs",
	}
	type target struct {
		kinds  []string
		status int
	}
	for _, tc := range []struct {
		name       string
		targets    []target
		unfiltered bool
		want       []string
	}{
		{
			name:       "flag disabled keeps tools without Tekton",
			targets:    []target{{}},
			unfiltered: true,
			want:       allTools,
		},
		{
			name:    "definitions without Run APIs cannot start",
			targets: []target{{kinds: []string{"Pipeline", "Task"}}},
		},
		{
			name: "definitions and Runs on different targets cannot start",
			targets: []target{
				{kinds: []string{"Pipeline", "Task"}},
				{kinds: []string{"PipelineRun", "TaskRun"}},
			},
			want: runTools,
		},
		{
			name: "PipelineRun logs require TaskRuns on the same target",
			targets: []target{
				{kinds: []string{"PipelineRun"}},
				{kinds: []string{"TaskRun"}},
			},
			want: []string{
				"tekton_pipelinerun_lifecycle",
				"tekton_pipelinerun_diagnose",
				"tekton_taskrun_restart",
				"tekton_taskrun_logs",
			},
		},
		{
			name: "complete secondary target enables every tool",
			targets: []target{
				{},
				{kinds: []string{"Pipeline", "PipelineRun", "Task", "TaskRun"}},
			},
			want: allTools,
		},
		{
			name:    "all targets definitively missing Tekton hide tools",
			targets: []target{{}, {}},
		},
		{
			name:    "forbidden discovery keeps uncertain tools",
			targets: []target{{status: http.StatusForbidden}},
			want:    allTools,
		},
		{
			name:    "server discovery failure keeps uncertain tools",
			targets: []target{{status: http.StatusInternalServerError}},
			want:    allTools,
		},
		{
			name:    "not found and forbidden discovery remain uncertain",
			targets: []target{{}, {status: http.StatusForbidden}},
			want:    allTools,
		},
		{
			name: "partial resource discovery and failed target remain uncertain",
			targets: []target{
				{kinds: []string{"PipelineRun"}},
				{status: http.StatusForbidden},
			},
			want: allTools,
		},
	} {
		s.Run(tc.name, func() {
			s.ResetHandlers()
			kubeconfig := s.Kubeconfig()
			for i, target := range tc.targets {
				server := s.MockServer
				if i > 0 {
					server = test.NewMockServer()
					defer server.Close()
					kubeconfig.Clusters["secondary"] = server.Kubeconfig().Clusters["fake"]
					kubeconfig.Contexts["secondary"] = &clientcmdapi.Context{
						Cluster: "secondary", AuthInfo: "fake",
					}
				}
				resources := metav1.APIResourceList{GroupVersion: "tekton.dev/v1"}
				for _, kind := range target.kinds {
					resources.APIResources = append(resources.APIResources, metav1.APIResource{
						Name: strings.ToLower(kind) + "s", Kind: kind, Namespaced: true,
					})
				}
				discovery := test.NewDiscoveryClientHandler()
				if len(target.kinds) > 0 || target.status != 0 {
					discovery.AddAPIResourceList(resources)
				}
				server.Handle(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					if req.URL.Path == "/apis/tekton.dev/v1" && target.status != 0 {
						http.Error(w, http.StatusText(target.status), target.status)
						return
					}
					discovery.ServeHTTP(w, req)
				}))
			}
			s.Cfg.KubeConfig.SetForTest(test.KubeconfigFile(s.T(), kubeconfig))
			s.Cfg.Toolsets.SetForTest([]string{"tekton"})
			s.Cfg.ReadOnly.SetForTest(false)
			s.Cfg.EnableTargetCompatibilityToolFilters.SetForTest(!tc.unfiltered)
			s.InitMcpClient()

			tools, err := s.ListTools()
			s.Require().NoError(err)
			names := make([]string, 0, len(tools.Tools))
			for _, tool := range tools.Tools {
				names = append(names, tool.Name)
			}
			s.ElementsMatch(tc.want, names)
			s.T().Logf("MCP tools/list: %v", names)
		})
	}
}
