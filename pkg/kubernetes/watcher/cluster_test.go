package watcher

import (
	"errors"
	"fmt"
	"net/http"
	"sync/atomic"
	"testing"
	"time"

	"github.com/stretchr/testify/suite"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/discovery"
	"k8s.io/client-go/discovery/cached/memory"

	"github.com/containers/kubernetes-mcp-server/internal/test"
)

const (
	// eventuallyTick is the polling interval for Eventually assertions
	eventuallyTick = time.Millisecond
	// Eventually ceilings: generous so slow CI runners (macos-15-intel under -race)
	// don't flake. Eventually short-circuits on success, so the ceiling costs nothing
	// on the happy path.
	watcherStateTimeout = 5 * time.Second // waiting for initial state capture
	watcherPollTimeout  = 5 * time.Second // waiting for poll onChange / debounce timer
	// watcherNeverWindow bounds Never assertions; kept small as Never always waits the
	// full duration.
	watcherNeverWindow = 250 * time.Millisecond
)

type ClusterStateTestSuite struct {
	suite.Suite
	mockServer *test.MockServer
}

func (s *ClusterStateTestSuite) SetupTest() {
	s.mockServer = test.NewMockServer()
}

func (s *ClusterStateTestSuite) TearDownTest() {
	if s.mockServer != nil {
		s.mockServer.Close()
	}
}

// waitForWatcherInitialState waits for the watcher to capture initial state
func (s *ClusterStateTestSuite) waitForWatcherInitialState(watcher *ClusterState) {
	s.Eventually(func() bool {
		watcher.mu.Lock()
		defer watcher.mu.Unlock()
		return len(watcher.lastKnownState.apiGroups) > 0
	}, watcherStateTimeout, eventuallyTick, "timeout waiting for watcher to capture initial state")
}

func (s *ClusterStateTestSuite) TestNewClusterState() {
	s.Run("creates watcher with default settings", func() {
		s.mockServer.Handle(test.NewDiscoveryClientHandler())
		discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(s.mockServer.Config()))

		watcher := NewClusterState(s.T().Context(), discoveryClient, 0, 0)

		s.Run("initializes with default poll interval at 30s", func() {
			s.Equal(30*time.Second, watcher.pollInterval)
		})
		s.Run("initializes with default debounce window at 5s", func() {
			s.Equal(5*time.Second, watcher.debounceWindow)
		})
		s.Run("initializes channels", func() {
			s.NotNil(watcher.stopCh)
			s.NotNil(watcher.stoppedCh)
		})
		s.Run("stores discovery client", func() {
			s.NotNil(watcher.discoveryClient)
			s.Equal(discoveryClient, watcher.discoveryClient)
		})
	})

	s.Run("uses provided poll interval", func() {
		s.mockServer.Handle(test.NewDiscoveryClientHandler())
		discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(s.mockServer.Config()))

		watcher := NewClusterState(s.T().Context(), discoveryClient, 500*time.Millisecond, 0)

		s.Run("uses custom poll interval", func() {
			s.Equal(500*time.Millisecond, watcher.pollInterval)
		})
		s.Run("uses default debounce window", func() {
			s.Equal(5*time.Second, watcher.debounceWindow)
		})
	})

	s.Run("uses provided debounce window", func() {
		s.mockServer.Handle(test.NewDiscoveryClientHandler())
		discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(s.mockServer.Config()))

		watcher := NewClusterState(s.T().Context(), discoveryClient, 0, 250*time.Millisecond)

		s.Run("uses default poll interval", func() {
			s.Equal(30*time.Second, watcher.pollInterval)
		})
		s.Run("uses custom debounce window", func() {
			s.Equal(250*time.Millisecond, watcher.debounceWindow)
		})
	})

	s.Run("uses both provided timings", func() {
		s.mockServer.Handle(test.NewDiscoveryClientHandler())
		discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(s.mockServer.Config()))

		watcher := NewClusterState(s.T().Context(), discoveryClient, 100*time.Millisecond, 50*time.Millisecond)

		s.Run("uses custom poll interval", func() {
			s.Equal(100*time.Millisecond, watcher.pollInterval)
		})
		s.Run("uses custom debounce window", func() {
			s.Equal(50*time.Millisecond, watcher.debounceWindow)
		})
	})

	s.Run("non-positive poll interval uses default", func() {
		s.mockServer.Handle(test.NewDiscoveryClientHandler())
		discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(s.mockServer.Config()))

		s.Run("zero uses default", func() {
			watcher := NewClusterState(s.T().Context(), discoveryClient, 0, 0)
			s.Equal(30*time.Second, watcher.pollInterval)
		})

		s.Run("negative uses default", func() {
			watcher := NewClusterState(s.T().Context(), discoveryClient, -100*time.Millisecond, 0)
			s.Equal(30*time.Second, watcher.pollInterval)
		})
	})

	s.Run("non-positive debounce window uses default", func() {
		s.mockServer.Handle(test.NewDiscoveryClientHandler())
		discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(s.mockServer.Config()))

		s.Run("zero uses default", func() {
			watcher := NewClusterState(s.T().Context(), discoveryClient, 0, 0)
			s.Equal(5*time.Second, watcher.debounceWindow)
		})

		s.Run("negative uses default", func() {
			watcher := NewClusterState(s.T().Context(), discoveryClient, 0, -50*time.Millisecond)
			s.Equal(5*time.Second, watcher.debounceWindow)
		})
	})
}

func (s *ClusterStateTestSuite) TestWatch() {
	s.Run("captures initial cluster state", func() {
		s.mockServer.Handle(test.NewDiscoveryClientHandler())
		discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(s.mockServer.Config()))
		watcher := NewClusterState(s.T().Context(), discoveryClient, 0, 0)

		var callCount atomic.Int32
		onChange := func() error {
			callCount.Add(1)
			return nil
		}

		go func() {
			watcher.Watch(s.T().Context(), onChange)
		}()
		s.T().Cleanup(watcher.Close)

		s.waitForWatcherInitialState(watcher)

		s.Run("captures API groups", func() {
			s.NotEmpty(watcher.lastKnownState.apiGroups, "should capture at least one API group (apps)")
			s.Contains(watcher.lastKnownState.apiGroups, "apps")
		})
		s.Run("detects non-OpenShift cluster", func() {
			s.False(watcher.lastKnownState.isOpenShift)
		})
		s.Run("does not trigger onChange on initial state", func() {
			s.Equal(int32(0), callCount.Load())
		})
	})

	s.Run("detects cluster state changes", func() {
		s.mockServer.ResetHandlers()
		handler := test.NewDiscoveryClientHandler()
		s.mockServer.Handle(handler)
		discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(s.mockServer.Config()))

		// Create watcher with very short intervals for testing
		watcher := NewClusterState(s.T().Context(), discoveryClient, 0, 0)
		watcher.pollInterval = 50 * time.Millisecond
		watcher.debounceWindow = 20 * time.Millisecond

		var callCount atomic.Int32
		onChange := func() error {
			callCount.Add(1)
			return nil
		}

		go func() {
			watcher.Watch(s.T().Context(), onChange)
		}()
		s.T().Cleanup(watcher.Close)

		s.waitForWatcherInitialState(watcher)

		// Modify the handler to add new API groups
		handler.AddAPIResourceList(metav1.APIResourceList{GroupVersion: "custom.example.com/v1"})

		// Wait for change detection - the watcher invalidates the cache on each poll
		s.Eventually(func() bool {
			return callCount.Load() >= 1
		}, watcherPollTimeout, eventuallyTick, "timeout waiting for onChange callback")

		s.GreaterOrEqual(callCount.Load(), int32(1), "onChange should be called at least once")
	})

	s.Run("detects OpenShift cluster", func() {
		s.mockServer.ResetHandlers()
		s.mockServer.Handle(test.NewInOpenShiftHandler())
		discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(s.mockServer.Config()))

		watcher := NewClusterState(s.T().Context(), discoveryClient, 0, 0)

		var callCount atomic.Int32
		onChange := func() error {
			callCount.Add(1)
			return nil
		}

		go func() {
			watcher.Watch(s.T().Context(), onChange)
		}()
		s.T().Cleanup(watcher.Close)

		// Wait for the watcher to capture initial state
		s.waitForWatcherInitialState(watcher)

		s.Run("detects OpenShift via API groups", func() {
			s.True(watcher.lastKnownState.isOpenShift)
		})
		s.Run("captures OpenShift API groups", func() {
			s.Contains(watcher.lastKnownState.apiGroups, "project.openshift.io")
		})
	})

	s.Run("handles onChange callback errors gracefully", func() {
		s.mockServer.ResetHandlers()
		handler := test.NewDiscoveryClientHandler()
		s.mockServer.Handle(handler)
		discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(s.mockServer.Config()))

		watcher := NewClusterState(s.T().Context(), discoveryClient, 0, 0)
		watcher.pollInterval = 50 * time.Millisecond
		watcher.debounceWindow = 20 * time.Millisecond

		var errorCallCount atomic.Int32
		expectedErr := errors.New("reload failed")
		onChange := func() error {
			errorCallCount.Add(1)
			return expectedErr
		}

		go func() {
			watcher.Watch(s.T().Context(), onChange)
		}()
		s.T().Cleanup(watcher.Close)

		// Wait for the watcher to start and capture initial state
		s.waitForWatcherInitialState(watcher)

		// Modify the handler to trigger a change
		handler.AddAPIResourceList(metav1.APIResourceList{GroupVersion: "error.trigger/v1"})

		// Wait for onChange to be called (which returns an error)
		s.Eventually(func() bool {
			return errorCallCount.Load() >= 1
		}, watcherPollTimeout, eventuallyTick, "timeout waiting for onChange callback")

		s.GreaterOrEqual(errorCallCount.Load(), int32(1), "onChange should be called even when it returns an error")
	})
}

// statusHandler answers every request with a metav1.Status error of the given code
// and counts the requests it receives.
func statusHandler(code int, reason string, requests *atomic.Int32) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		requests.Add(1)
		w.Header().Set("Content-Type", "application/json")
		w.WriteHeader(code)
		_, _ = fmt.Fprintf(w, `{"kind":"Status","apiVersion":"v1","metadata":{},"status":"Failure","reason":%q,"code":%d}`, reason, code)
	})
}

func (s *ClusterStateTestSuite) TestWatchTwice() {
	var requests atomic.Int32
	discoveryHandler := test.NewDiscoveryClientHandler()
	s.mockServer.Handle(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
		requests.Add(1)
		discoveryHandler.ServeHTTP(w, req)
	}))
	discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(s.mockServer.Config()))
	watcher := NewClusterState(s.T().Context(), discoveryClient, time.Hour, 0)
	s.T().Cleanup(watcher.Close)

	watcher.Watch(s.T().Context(), func() error { return nil })
	afterFirst := requests.Load()
	discoveryClient.Invalidate()
	watcher.Watch(s.T().Context(), func() error { return nil })

	s.Greater(afterFirst, int32(0), "the first call should capture the cluster state")
	s.Equal(afterFirst, requests.Load(), "the second call should return without calling discovery")
}

func (s *ClusterStateTestSuite) TestWatchAuthErrors() {
	for _, tc := range []struct {
		code   int
		reason string
	}{
		{http.StatusUnauthorized, "Unauthorized"},
		{http.StatusForbidden, "Forbidden"},
	} {
		s.Run(fmt.Sprintf("stops polling when discovery is refused with %d", tc.code), func() {
			s.mockServer.ResetHandlers()
			var requests atomic.Int32
			s.mockServer.Handle(statusHandler(tc.code, tc.reason, &requests))
			discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(s.mockServer.Config()))
			watcher := NewClusterState(s.T().Context(), discoveryClient, 0, 0)
			watcher.pollInterval = 20 * time.Millisecond
			s.T().Cleanup(watcher.Close)

			watcher.Watch(s.T().Context(), func() error { return nil })
			afterInitialCapture := requests.Load()

			s.Never(func() bool {
				return requests.Load() > afterInitialCapture
			}, watcherNeverWindow, 10*time.Millisecond, "should not poll after the API server refused discovery")
		})
	}

	s.Run("retries a 401 once but not a 403", func() {
		initialRequests := func(code int, reason string) int32 {
			s.mockServer.ResetHandlers()
			var requests atomic.Int32
			s.mockServer.Handle(statusHandler(code, reason, &requests))
			discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(s.mockServer.Config()))
			watcher := NewClusterState(s.T().Context(), discoveryClient, 0, 0)
			s.T().Cleanup(watcher.Close)
			watcher.Watch(s.T().Context(), func() error { return nil })
			return requests.Load()
		}
		forbidden := initialRequests(http.StatusForbidden, "Forbidden")
		unauthorized := initialRequests(http.StatusUnauthorized, "Unauthorized")
		s.Greater(forbidden, int32(0), "should call discovery")
		s.Equal(2*forbidden, unauthorized, "a 401 should repeat discovery exactly once, a 403 not at all")
	})

	s.Run("keeps watching when the 401 retry succeeds", func() {
		for _, tc := range []struct {
			name         string
			refuseAtPoll bool
		}{
			{"at start", false},
			{"while polling", true},
		} {
			s.Run(tc.name, func() {
				s.mockServer.ResetHandlers()
				var refuseNext atomic.Bool
				var refusedRequests, polls atomic.Int32
				discoveryHandler := test.NewDiscoveryClientHandler()
				unauthorized := statusHandler(http.StatusUnauthorized, "Unauthorized", &refusedRequests)
				s.mockServer.Handle(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
					if refuseNext.CompareAndSwap(true, false) {
						unauthorized.ServeHTTP(w, req)
						return
					}
					polls.Add(1)
					discoveryHandler.ServeHTTP(w, req)
				}))
				discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(s.mockServer.Config()))
				watcher := NewClusterState(s.T().Context(), discoveryClient, 0, 0)
				watcher.pollInterval = 20 * time.Millisecond
				s.T().Cleanup(watcher.Close)

				refuseNext.Store(!tc.refuseAtPoll)
				watcher.Watch(s.T().Context(), func() error { return nil })
				s.waitForWatcherInitialState(watcher)
				if tc.refuseAtPoll {
					refuseNext.Store(true)
				}
				s.Eventually(func() bool {
					return refusedRequests.Load() == 1
				}, watcherPollTimeout, eventuallyTick, "the API server should refuse one request")
				afterRefusal := polls.Load()

				s.Eventually(func() bool {
					return polls.Load() > afterRefusal+5
				}, watcherPollTimeout, eventuallyTick, "should keep polling after the retry succeeded")
				select {
				case <-watcher.stoppedCh:
					s.Fail("the polling loop should still run")
				default:
				}
			})
		}
	})

	s.Run("keeps polling when discovery fails for other reasons", func() {
		s.mockServer.ResetHandlers()
		var requests atomic.Int32
		s.mockServer.Handle(statusHandler(http.StatusInternalServerError, "InternalError", &requests))
		discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(s.mockServer.Config()))
		watcher := NewClusterState(s.T().Context(), discoveryClient, 0, 0)
		watcher.pollInterval = 20 * time.Millisecond
		s.T().Cleanup(watcher.Close)

		watcher.Watch(s.T().Context(), func() error { return nil })
		afterInitialCapture := requests.Load()

		s.Eventually(func() bool {
			return requests.Load() > afterInitialCapture
		}, watcherPollTimeout, eventuallyTick, "should keep polling after a non-auth error")
	})

	s.Run("stops polling when discovery starts being refused", func() {
		s.mockServer.ResetHandlers()
		var refused atomic.Bool
		var refusedRequests atomic.Int32
		discoveryHandler := test.NewDiscoveryClientHandler()
		forbidden := statusHandler(http.StatusForbidden, "Forbidden", &refusedRequests)
		s.mockServer.Handle(http.HandlerFunc(func(w http.ResponseWriter, req *http.Request) {
			if refused.Load() {
				forbidden.ServeHTTP(w, req)
				return
			}
			discoveryHandler.ServeHTTP(w, req)
		}))
		discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(s.mockServer.Config()))
		watcher := NewClusterState(s.T().Context(), discoveryClient, 0, 0)
		watcher.pollInterval = 20 * time.Millisecond
		s.T().Cleanup(watcher.Close)

		watcher.Watch(s.T().Context(), func() error { return nil })
		s.waitForWatcherInitialState(watcher)
		refused.Store(true)

		s.Eventually(func() bool {
			return refusedRequests.Load() > 0
		}, watcherPollTimeout, eventuallyTick, "should poll until the API server refuses discovery")
		s.Eventually(func() bool {
			select {
			case <-watcher.stoppedCh:
				return true
			default:
				return false
			}
		}, watcherPollTimeout, eventuallyTick, "should stop the polling loop after the refusal")
		s.Run("close returns after the loop stopped", func() {
			done := make(chan struct{})
			go func() {
				watcher.Close()
				close(done)
			}()
			s.Eventually(func() bool {
				select {
				case <-done:
					return true
				default:
					return false
				}
			}, watcherStateTimeout, eventuallyTick, "Close should not block")
		})
	})
}

func (s *ClusterStateTestSuite) TestClose() {
	s.Run("stops watcher gracefully", func() {
		s.mockServer.Handle(test.NewDiscoveryClientHandler())
		discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(s.mockServer.Config()))

		watcher := NewClusterState(s.T().Context(), discoveryClient, 0, 0)
		watcher.pollInterval = 50 * time.Millisecond
		watcher.debounceWindow = 10 * time.Millisecond

		var callCount atomic.Int32
		onChange := func() error {
			callCount.Add(1)
			return nil
		}

		go func() {
			watcher.Watch(s.T().Context(), onChange)
		}()

		// Wait for the watcher to start
		s.waitForWatcherInitialState(watcher)

		watcher.Close()

		s.Run("stops polling", func() {
			beforeCount := callCount.Load()
			// Wait longer than poll interval to verify no more polling
			// We expect this to never happen because no callbacks should be triggered after close
			s.Never(func() bool {
				return callCount.Load() > beforeCount
			}, watcherNeverWindow, eventuallyTick, "should not poll after close")
			afterCount := callCount.Load()
			s.Equal(beforeCount, afterCount, "should not poll after close")
		})
	})

	s.Run("handles multiple close calls", func() {
		s.mockServer.Handle(test.NewDiscoveryClientHandler())
		discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(s.mockServer.Config()))

		watcher := NewClusterState(s.T().Context(), discoveryClient, 0, 0)
		onChange := func() error { return nil }
		watcher.Watch(s.T().Context(), onChange)

		s.NotPanics(func() {
			watcher.Close()
			watcher.Close()
		})
	})

	s.Run("stops debounce timer on close", func() {
		s.mockServer.ResetHandlers()
		handler := test.NewDiscoveryClientHandler()
		s.mockServer.Handle(handler)
		discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(s.mockServer.Config()))

		watcher := NewClusterState(s.T().Context(), discoveryClient, 0, 0)
		watcher.pollInterval = 30 * time.Millisecond
		watcher.debounceWindow = 500 * time.Millisecond // Long debounce window

		var callCount atomic.Int32
		onChange := func() error {
			callCount.Add(1)
			return nil
		}

		go func() {
			watcher.Watch(s.T().Context(), onChange)
		}()

		// Wait for the watcher to start
		s.waitForWatcherInitialState(watcher)

		// Modify the handler to trigger a change and start the debounce timer
		handler.AddAPIResourceList(metav1.APIResourceList{GroupVersion: "trigger.change/v1"})

		// Wait for the change to be detected (debounce timer starts)
		s.Eventually(func() bool {
			watcher.mu.Lock()
			defer watcher.mu.Unlock()
			return watcher.debounceTimer != nil
		}, watcherPollTimeout, eventuallyTick, "timeout waiting for debounce timer to start")

		// Close the watcher before debounce window expires
		watcher.Close()

		s.Run("debounce timer is stopped", func() {
			// Verify onChange was not called (debounce timer was stopped)
			s.Equal(int32(0), callCount.Load(), "onChange should not be called because debounce timer was stopped")
		})
	})

	s.Run("handles close with nil channels", func() {
		watcher := &ClusterState{
			stopCh:    nil,
			stoppedCh: nil,
		}

		s.NotPanics(watcher.Close)
	})

	s.Run("handles close on unstarted watcher", func() {
		s.mockServer.Handle(test.NewDiscoveryClientHandler())
		discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(s.mockServer.Config()))

		watcher := NewClusterState(s.T().Context(), discoveryClient, 0, 0)
		// Don't call Watch() - the watcher goroutine is never started

		// Close the stoppedCh channel since the goroutine never started
		close(watcher.stoppedCh)

		s.NotPanics(watcher.Close)
	})
}

func (s *ClusterStateTestSuite) TestCaptureState() {
	s.Run("captures API groups sorted alphabetically", func() {
		handler := test.NewDiscoveryClientHandler(
			metav1.APIResourceList{GroupVersion: "zebra.example.com/v1"},
			metav1.APIResourceList{GroupVersion: "alpha.example.com/v1"},
		)
		s.mockServer.Handle(handler)
		discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(s.mockServer.Config()))

		watcher := NewClusterState(s.T().Context(), discoveryClient, 0, 0)
		state := watcher.captureState()

		s.Run("sorts groups alphabetically", func() {
			// Should have alpha, apps (from default handler), and zebra
			s.GreaterOrEqual(len(state.apiGroups), 3)
			// Find our custom groups
			alphaIdx := -1
			zebraIdx := -1
			for i, group := range state.apiGroups {
				if group == "alpha.example.com" {
					alphaIdx = i
				}
				if group == "zebra.example.com" {
					zebraIdx = i
				}
			}
			s.NotEqual(-1, alphaIdx, "should contain alpha.example.com")
			s.NotEqual(-1, zebraIdx, "should contain zebra.example.com")
			s.Less(alphaIdx, zebraIdx, "alpha should come before zebra")
		})
	})

	s.Run("handles discovery client errors gracefully", func() {
		// Create a mock server that returns 500 errors
		mockServer := test.NewMockServer()
		defer mockServer.Close()

		// Handler that returns 500 for all requests
		errorHandler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			http.Error(w, "Internal Server Error", http.StatusInternalServerError)
		})
		mockServer.Handle(errorHandler)

		discoveryClient := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(mockServer.Config()))
		watcher := &ClusterState{
			discoveryClient: discoveryClient,
		}

		state := watcher.captureState()

		s.Run("returns empty API groups on error", func() {
			s.Empty(state.apiGroups)
		})
		s.Run("still checks OpenShift status", func() {
			s.False(state.isOpenShift)
		})
	})

	s.Run("detects cluster state differences", func() {
		// Create first mock server with standard groups
		mockServer1 := test.NewMockServer()
		defer mockServer1.Close()
		handler1 := test.NewDiscoveryClientHandler()
		mockServer1.Handle(handler1)
		discoveryClient1 := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(mockServer1.Config()))

		watcher := &ClusterState{discoveryClient: discoveryClient1}
		state1 := watcher.captureState()

		// Create second mock server with additional groups
		mockServer2 := test.NewMockServer()
		defer mockServer2.Close()
		handler2 := test.NewDiscoveryClientHandler(
			metav1.APIResourceList{GroupVersion: "new.group/v1"},
		)
		mockServer2.Handle(handler2)
		discoveryClient2 := memory.NewMemCacheClient(discovery.NewDiscoveryClientForConfigOrDie(mockServer2.Config()))

		watcher.discoveryClient = discoveryClient2
		state2 := watcher.captureState()

		s.Run("detects different API group count", func() {
			s.NotEqual(len(state1.apiGroups), len(state2.apiGroups), "API group counts should differ")
		})
		s.Run("detects new API groups", func() {
			s.Contains(state2.apiGroups, "new.group")
			s.NotContains(state1.apiGroups, "new.group")
		})
	})
}

func TestClusterState(t *testing.T) {
	suite.Run(t, new(ClusterStateTestSuite))
}
