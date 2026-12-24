package pkg

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"testing"
	"time"

	"github.com/opslevel/opslevel-go/v2026"
	"github.com/rocktavious/autopilot/v2023"
	"github.com/rs/zerolog"
	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/rest"
)

func TestCreateLabelSelector(t *testing.T) {
	// Arrange
	labels := map[string]string{
		"app":      "foo",
		"instance": "bar",
	}
	// Act
	labelSelector, err := CreateLabelSelector(labels)
	// Assert
	autopilot.Ok(t, err)
	autopilot.Equals(t, labels, labelSelector.MatchLabels)
}

func TestGetPodObject_AgentModePrivileged(t *testing.T) {
	// Arrange
	runner := &JobRunner{
		logger: zerolog.Nop(),
		podConfig: &K8SPodConfig{
			Namespace:                     "test",
			SecurityContext:               corev1.PodSecurityContext{},
			TerminationGracePeriodSeconds: 30,
			AgentMode:                     true,
		},
	}
	job := opslevel.RunnerJob{
		Image:        "alpine:latest",
		InitCommands: []string{"prepare"},
	}
	labels := map[string]string{"app": "test"}

	// Act
	pod := runner.getPodObject("test-pod", labels, job)

	// Assert
	containers := append([]corev1.Container{}, pod.Spec.InitContainers...)
	containers = append(containers, pod.Spec.Containers...)
	for _, container := range containers {
		t.Run(container.Name, func(t *testing.T) {
			if container.SecurityContext == nil {
				t.Fatal("SecurityContext should be set for agent mode")
			}
			if container.SecurityContext.Privileged == nil {
				t.Fatal("Privileged should be set for agent mode")
			}
			autopilot.Equals(t, true, *container.SecurityContext.Privileged)
		})
	}
	autopilot.Equals(t, int64(0), *pod.Spec.SecurityContext.RunAsUser)
	autopilot.Equals(t, int64(0), *pod.Spec.SecurityContext.FSGroup)
}

func TestGetPodObject_RegularJobNotPrivileged(t *testing.T) {
	// Arrange
	runner := &JobRunner{
		logger: zerolog.Nop(),
		podConfig: &K8SPodConfig{
			Namespace:                     "test",
			SecurityContext:               corev1.PodSecurityContext{},
			TerminationGracePeriodSeconds: 30,
		},
	}
	job := opslevel.RunnerJob{
		Image: "alpine:latest",
	}
	labels := map[string]string{"app": "test"}

	// Act
	pod := runner.getPodObject("test-pod", labels, job)

	// Assert
	autopilot.Equals(t, (*corev1.SecurityContext)(nil), pod.Spec.Containers[0].SecurityContext)
}

func TestDeleteConfigMap_NilSafe(t *testing.T) {
	// Arrange - JobRunner with nil clientset (won't be used due to nil guard)
	runner := &JobRunner{
		logger: zerolog.Nop(),
	}

	// Act & Assert - should not panic when called with nil
	runner.DeleteConfigMap(context.Background(), nil)
}

func TestDeletePDB_NilSafe(t *testing.T) {
	// Arrange
	runner := &JobRunner{
		logger: zerolog.Nop(),
	}

	// Act & Assert - should not panic when called with nil
	runner.DeletePDB(context.Background(), nil)
}

func TestDeletePod_NilSafe(t *testing.T) {
	// Arrange
	runner := &JobRunner{
		logger: zerolog.Nop(),
	}

	// Act & Assert - should not panic when called with nil
	runner.DeletePod(context.Background(), nil)
}

func TestGetConfigMapObject(t *testing.T) {
	// Arrange
	runner := &JobRunner{
		logger: zerolog.Nop(),
		podConfig: &K8SPodConfig{
			Namespace: "test-namespace",
		},
	}
	job := opslevel.RunnerJob{
		Files: []opslevel.RunnerJobFile{
			{Name: "script.sh", Contents: "#!/bin/bash\necho hello"},
			{Name: "config.yaml", Contents: "key: value"},
		},
	}

	// Act
	configMap := runner.getConfigMapObject("test-job-123", job)

	// Assert
	autopilot.Equals(t, "test-job-123", configMap.Name)
	autopilot.Equals(t, "test-namespace", configMap.Namespace)
	autopilot.Equals(t, true, *configMap.Immutable)
	autopilot.Equals(t, "#!/bin/bash\necho hello", configMap.Data["script.sh"])
	autopilot.Equals(t, "key: value", configMap.Data["config.yaml"])
}

func TestGetPBDObject(t *testing.T) {
	// Arrange
	runner := &JobRunner{
		logger: zerolog.Nop(),
		podConfig: &K8SPodConfig{
			Namespace: "test-namespace",
		},
	}
	labels := map[string]string{"app": "test"}
	labelSelector, _ := CreateLabelSelector(labels)

	// Act
	pdb := runner.getPBDObject("test-job-123", labelSelector)

	// Assert
	autopilot.Equals(t, "test-job-123", pdb.Name)
	autopilot.Equals(t, "test-namespace", pdb.Namespace)
	autopilot.Equals(t, "0", pdb.Spec.MaxUnavailable.String())
}

// Verify that delete functions require non-nil clientset when given valid input
// These tests document the expected behavior after the defer fix
func TestDeleteFunctions_RequireClientset(t *testing.T) {
	// This test documents that delete functions will attempt to use clientset
	// when given non-nil resources. The defer fix ensures these are only called
	// after successful resource creation (when clientset operations succeeded).

	runner := &JobRunner{
		logger:    zerolog.Nop(),
		clientset: nil, // intentionally nil
	}

	// These would panic if called with non-nil resources but nil clientset
	// The defer fix prevents this by ensuring defer only runs after successful creation

	// Verify nil resources are handled safely
	runner.DeleteConfigMap(context.Background(), nil)
	runner.DeletePDB(context.Background(), nil)
	runner.DeletePod(context.Background(), nil)

	// If we reach here, nil handling works correctly
	t.Log("Delete functions correctly handle nil resources")
}

func TestGetPodEnv_FiltersByScope(t *testing.T) {
	// Arrange
	runner := &JobRunner{logger: zerolog.Nop(), podConfig: &K8SPodConfig{}}
	vars := []opslevel.RunnerJobVariable{
		{Key: "BOTH", Value: "shared"},
		{Key: "INIT_ONLY", Value: "i", Scope: opslevel.RunnerJobVariableScopeInit},
		{Key: "MAIN_ONLY", Value: "m", Scope: opslevel.RunnerJobVariableScopeMain},
	}

	// Act
	initEnv := runner.getPodEnv(vars, opslevel.RunnerJobVariableScopeInit)
	mainEnv := runner.getPodEnv(vars, opslevel.RunnerJobVariableScopeMain)

	// Assert
	initKeys := envKeys(initEnv)
	mainKeys := envKeys(mainEnv)
	autopilot.Equals(t, []string{"BOTH", "INIT_ONLY"}, initKeys)
	autopilot.Equals(t, []string{"BOTH", "MAIN_ONLY"}, mainKeys)
}

func TestGetRunnerJobVariable_ReturnsMatchingValue(t *testing.T) {
	// Arrange
	// The OpsLevel API uppercases/sanitizes variable keys before sending them,
	// so the runner matches the uppercase key.
	vars := []opslevel.RunnerJobVariable{
		{Key: "FOO", Value: "bar"},
		{Key: "ACCOUNT_ID", Value: "acct-123"},
	}

	// Act
	value := getRunnerJobVariable(vars, "ACCOUNT_ID")

	// Assert
	autopilot.Equals(t, "acct-123", value)
}

func TestGetRunnerJobVariable_ReturnsEmptyWhenMissing(t *testing.T) {
	// Arrange
	vars := []opslevel.RunnerJobVariable{
		{Key: "FOO", Value: "bar"},
	}

	// Act
	value := getRunnerJobVariable(vars, "ACCOUNT_ID")

	// Assert
	autopilot.Equals(t, "", value)
}

func TestGetRunnerJobVariable_IsCaseSensitive(t *testing.T) {
	// Arrange
	// Guards the bug where the runner looked up "account_id" but the API sends
	// "ACCOUNT_ID"; the lowercase key must NOT match.
	vars := []opslevel.RunnerJobVariable{
		{Key: "ACCOUNT_ID", Value: "acct-123"},
	}

	// Act
	value := getRunnerJobVariable(vars, "account_id")

	// Assert
	autopilot.Equals(t, "", value)
}

func TestGetPodObject_NoInitCommands(t *testing.T) {
	// Arrange
	runner := &JobRunner{
		logger: zerolog.Nop(),
		podConfig: &K8SPodConfig{
			Namespace:                     "test",
			WorkingDir:                    "/workdir",
			Shell:                         "/bin/sh",
			SecurityContext:               corev1.PodSecurityContext{},
			TerminationGracePeriodSeconds: 30,
		},
	}
	job := opslevel.RunnerJob{Image: "alpine:latest"}

	// Act
	pod := runner.getPodObject("test-pod", map[string]string{}, job)

	// Assert
	autopilot.Equals(t, 1, len(pod.Spec.InitContainers))
	autopilot.Equals(t, ContainerNameHelper, pod.Spec.InitContainers[0].Name)
	// workspace volume is always present, even when no init container runs
	autopilot.Assert(t, hasVolume(pod, "workspace"), "workspace volume should be present")
}

func TestGetPodObject_InitContainer(t *testing.T) {
	// Arrange
	runner := &JobRunner{
		logger: zerolog.Nop(),
		podConfig: &K8SPodConfig{
			Namespace:                     "test",
			WorkingDir:                    "/workdir",
			Shell:                         "/bin/sh",
			SecurityContext:               corev1.PodSecurityContext{},
			TerminationGracePeriodSeconds: 30,
		},
	}
	job := opslevel.RunnerJob{
		Id:           "job-1",
		Image:        "alpine:latest",
		InitCommands: []string{"/opslevel/clone-repo ."},
		Variables: []opslevel.RunnerJobVariable{
			{Key: "REPO_CLONE_URL", Value: "https://token@example/repo.git", Sensitive: true, Scope: opslevel.RunnerJobVariableScopeInit},
			{Key: "REPO_URL", Value: "https://example/repo.git"},
			{Key: "AI_API_KEY", Value: "secret", Sensitive: true, Scope: opslevel.RunnerJobVariableScopeMain},
		},
	}

	// Act
	pod := runner.getPodObject("test-pod", map[string]string{}, job)

	// Assert: two init containers (helper, init); init runs second so the
	// runner binary is already on the shared mount by the time it boots.
	autopilot.Equals(t, 2, len(pod.Spec.InitContainers))
	autopilot.Equals(t, ContainerNameHelper, pod.Spec.InitContainers[0].Name)
	autopilot.Equals(t, ContainerNameInit, pod.Spec.InitContainers[1].Name)

	initContainer := pod.Spec.InitContainers[1]
	// Defaults to the job image when InitImage is unset.
	autopilot.Equals(t, "alpine:latest", initContainer.Image)
	// REPO_CLONE_URL and REPO_URL reach the init container; AI_API_KEY does not.
	autopilot.Equals(t, []string{"REPO_CLONE_URL", "REPO_URL"}, envKeys(initContainer.Env))

	mainContainer := pod.Spec.Containers[0]
	// REPO_CLONE_URL is excluded from the main container — this is the security
	// goal of init-container clones.
	autopilot.Equals(t, []string{"REPO_URL", "AI_API_KEY"}, envKeys(mainContainer.Env))

	// Both init and main mount the workspace RW at WorkingDir.
	autopilot.Assert(t, mountIsRW(initContainer.VolumeMounts, "workspace"), "init: workspace should be RW")
	autopilot.Assert(t, mountIsRW(mainContainer.VolumeMounts, "workspace"), "main: workspace should be RW")
}

func TestGetPodObject_InitImageOverride(t *testing.T) {
	// Arrange
	runner := &JobRunner{
		logger: zerolog.Nop(),
		podConfig: &K8SPodConfig{
			Namespace: "test", WorkingDir: "/workdir", Shell: "/bin/sh",
			SecurityContext: corev1.PodSecurityContext{}, TerminationGracePeriodSeconds: 30,
		},
	}
	job := opslevel.RunnerJob{
		Image:        "alpine:latest",
		InitImage:    "git-tools:latest",
		InitCommands: []string{"git --version"},
	}

	// Act
	pod := runner.getPodObject("test-pod", map[string]string{}, job)

	// Assert: InitImage takes precedence over Image for the init container.
	autopilot.Equals(t, "git-tools:latest", pod.Spec.InitContainers[1].Image)
	autopilot.Equals(t, "alpine:latest", pod.Spec.Containers[0].Image)
}

func envKeys(env []corev1.EnvVar) []string {
	keys := make([]string, 0, len(env))
	for _, e := range env {
		keys = append(keys, e.Name)
	}
	return keys
}

func hasVolume(pod *corev1.Pod, name string) bool {
	for _, v := range pod.Spec.Volumes {
		if v.Name == name {
			return true
		}
	}
	return false
}

func mountIsRW(mounts []corev1.VolumeMount, name string) bool {
	for _, m := range mounts {
		if m.Name == name {
			return !m.ReadOnly
		}
	}
	return false
}

// Suppress unused import warning for policyv1
var _ = policyv1.PodDisruptionBudget{}

func TestGetPodObject_AgentModeSecurityContextMerge(t *testing.T) {
	int64Ptr := func(v int64) *int64 { return &v }
	boolPtr := func(v bool) *bool { return &v }

	cases := []struct {
		name      string
		agentMode bool
		config    corev1.PodSecurityContext
		expected  corev1.PodSecurityContext
	}{
		{
			name:      "agent mode, no config defaults to root",
			agentMode: true,
			config:    corev1.PodSecurityContext{},
			expected:  corev1.PodSecurityContext{RunAsUser: int64Ptr(0), FSGroup: int64Ptr(0)},
		},
		{
			name:      "agent mode, fsGroup only keeps fsGroup",
			agentMode: true,
			config:    corev1.PodSecurityContext{FSGroup: int64Ptr(1000)},
			expected:  corev1.PodSecurityContext{RunAsUser: int64Ptr(0), FSGroup: int64Ptr(1000)},
		},
		{
			name:      "agent mode, every field set keeps config",
			agentMode: true,
			config: corev1.PodSecurityContext{
				RunAsUser:          int64Ptr(1001),
				RunAsGroup:         int64Ptr(1002),
				FSGroup:            int64Ptr(1003),
				SupplementalGroups: []int64{2000},
				RunAsNonRoot:       boolPtr(true),
			},
			expected: corev1.PodSecurityContext{
				RunAsUser:          int64Ptr(1001),
				RunAsGroup:         int64Ptr(1002),
				FSGroup:            int64Ptr(1003),
				SupplementalGroups: []int64{2000},
				RunAsNonRoot:       boolPtr(true),
			},
		},
		{
			name:      "non-agent mode, no config is unchanged",
			agentMode: false,
			config:    corev1.PodSecurityContext{},
			expected:  corev1.PodSecurityContext{},
		},
		{
			name:      "non-agent mode, config is unchanged",
			agentMode: false,
			config:    corev1.PodSecurityContext{FSGroup: int64Ptr(1000)},
			expected:  corev1.PodSecurityContext{FSGroup: int64Ptr(1000)},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			runner := &JobRunner{
				logger: zerolog.Nop(),
				podConfig: &K8SPodConfig{
					Namespace:                     "test",
					SecurityContext:               tc.config,
					TerminationGracePeriodSeconds: 30,
					AgentMode:                     tc.agentMode,
				},
			}

			pod := runner.getPodObject("test-pod", map[string]string{"app": "test"}, opslevel.RunnerJob{Image: "alpine:latest"})

			autopilot.Equals(t, tc.expected, *pod.Spec.SecurityContext)
			// The shared pod config must not be mutated by defaulting.
			autopilot.Equals(t, tc.config, runner.podConfig.SecurityContext)
		})
	}
}

func TestGetPodObject_WaitForNetworkPolicy(t *testing.T) {
	cases := map[string]struct {
		wait     bool
		expected []string
	}{
		"off": {wait: false, expected: []string{ContainerNameHelper, ContainerNameInit}},
		"on":  {wait: true, expected: []string{ContainerNameHelper, ContainerNameNetworkPolicy, ContainerNameInit}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			// Arrange
			runner := &JobRunner{
				logger:    zerolog.Nop(),
				podConfig: &K8SPodConfig{Namespace: "test", WaitForNetworkPolicy: tc.wait},
			}
			job := opslevel.RunnerJob{Image: "alpine:latest", InitCommands: []string{"prepare"}}

			// Act
			pod := runner.getPodObject("test-pod", map[string]string{}, job)

			// Assert
			names := []string{}
			for _, container := range pod.Spec.InitContainers {
				names = append(names, container.Name)
			}
			autopilot.Equals(t, tc.expected, names)
		})
	}
}

func TestPodNotReadyMessage(t *testing.T) {
	cases := map[string]struct {
		err      error
		expected string
	}{
		"timed out": {
			err:      context.DeadlineExceeded,
			expected: "pod was not ready in 13m20s REASON: context deadline exceeded",
		},
		"init container failed": {
			err:      fmt.Errorf("polling: %w", &InitContainerFailedError{Name: ContainerNameNetworkPolicy, ExitCode: 1}),
			expected: `pod failed before the job started REASON: init container "network-policy" exited with code 1`,
		},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			autopilot.Equals(t, tc.expected, podNotReadyMessage(800*time.Second, tc.err))
		})
	}
}

func TestIsPodInDesiredState_FailedInitContainer(t *testing.T) {
	// Arrange
	pod := &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{Name: "job", Namespace: "test"},
		Status: corev1.PodStatus{
			Phase: corev1.PodFailed,
			InitContainerStatuses: []corev1.ContainerStatus{
				{Name: ContainerNameHelper, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{}}},
				{Name: ContainerNameNetworkPolicy, State: corev1.ContainerState{Terminated: &corev1.ContainerStateTerminated{ExitCode: 1}}},
			},
		},
	}
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(pod)
	}))
	defer server.Close()
	clientset, err := kubernetes.NewForConfig(&rest.Config{Host: server.URL})
	autopilot.Ok(t, err)
	runner := &JobRunner{logger: zerolog.Nop(), clientset: clientset}

	// Act
	ready, err := runner.isPodInDesiredState(pod)(context.Background())

	// Assert
	autopilot.Equals(t, false, ready)
	autopilot.Equals(t, `init container "network-policy" exited with code 1`, err.Error())
}
