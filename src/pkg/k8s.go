package pkg

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"strings"
	"sync"
	"time"

	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"

	"k8s.io/apimachinery/pkg/util/intstr"

	corev1 "k8s.io/api/core/v1"
	policyv1 "k8s.io/api/policy/v1"
	metav1 "k8s.io/apimachinery/pkg/apis/meta/v1"
	"k8s.io/apimachinery/pkg/util/wait"
	"k8s.io/client-go/kubernetes"
	"k8s.io/client-go/kubernetes/scheme"
	"k8s.io/client-go/rest"
	"k8s.io/client-go/tools/clientcmd"
	"k8s.io/client-go/tools/remotecommand"

	"github.com/opslevel/opslevel-go/v2026"
	"github.com/rs/zerolog"
	"github.com/spf13/viper"
)

const (
	ContainerNameHelper = "helper"
	// ContainerNameNetworkPolicy is the init container that waits for the pod's
	// NetworkPolicy to be enforced.
	ContainerNameNetworkPolicy = "network-policy"
	ContainerNameInit          = "init"
	ContainerNameJob           = "job"
)

var (
	ImageTagVersion string
	k8sValidated    bool

	k8sClientOnce   sync.Once
	sharedK8sConfig *rest.Config
	sharedK8sClient *kubernetes.Clientset
	k8sInitError    error
)

type JobConfig struct {
	Command       []string
	Namespace     string
	PodName       string
	ContainerName string
	Stdin         io.Reader
	Stdout        *SafeBuffer
	Stderr        *SafeBuffer
}

type JobRunner struct {
	runnerId  string
	logger    zerolog.Logger
	config    *rest.Config
	clientset *kubernetes.Clientset
	podConfig *K8SPodConfig
}

type JobOutcome struct {
	Message          string
	Outcome          opslevel.RunnerJobOutcomeEnum
	OutcomeVariables []opslevel.RunnerJobOutcomeVariable
}

func GetSharedK8sClient() (*rest.Config, *kubernetes.Clientset, error) {
	k8sClientOnce.Do(func() {
		sharedK8sConfig, k8sInitError = GetKubernetesConfig()
		if k8sInitError != nil {
			return
		}
		sharedK8sClient, k8sInitError = kubernetes.NewForConfig(sharedK8sConfig)
	})
	if k8sInitError != nil {
		return nil, nil, k8sInitError
	}
	return sharedK8sConfig, sharedK8sClient, nil
}

func LoadK8SClient() {
	_, _, err := GetSharedK8sClient()
	if err != nil {
		cobra.CheckErr(err)
	}
	k8sValidated = true
}

func NewJobRunner(runnerId string, path string) *JobRunner {
	if !k8sValidated {
		// It's ok if this function panics because we wouldn't beable to run jobs anyway
		LoadK8SClient()
	}
	// kubernetes.Clientset is thread-safe and designed to be shared across goroutines
	config, client, _ := GetSharedK8sClient() // Already validated by LoadK8SClient
	pod, err := ReadPodConfig(path)
	if err != nil {
		panic(err)
	}
	return &JobRunner{
		runnerId:  runnerId,
		logger:    log.With().Str("runner", runnerId).Logger(),
		config:    config,
		clientset: client,
		podConfig: pod,
	}
}

// getRunnerJobVariable returns the value of the job variable with the given key, if present.
func getRunnerJobVariable(configs []opslevel.RunnerJobVariable, key string) string {
	for _, config := range configs {
		if config.Key == key {
			return config.Value
		}
	}
	return ""
}

// getPodEnv returns the env vars to inject into a container for the given
// scope. Variables with no Scope set are visible to every container; variables
// with a Scope are only visible to containers running in that scope.
func (s *JobRunner) getPodEnv(configs []opslevel.RunnerJobVariable, scope opslevel.RunnerJobVariableScope) []corev1.EnvVar {
	output := make([]corev1.EnvVar, 0)
	for _, config := range configs {
		if config.Scope != "" && config.Scope != scope {
			continue
		}
		output = append(output, corev1.EnvVar{
			Name:  config.Key,
			Value: config.Value,
		})
	}
	return output
}

func (s *JobRunner) getConfigMapObject(identifier string, job opslevel.RunnerJob) *corev1.ConfigMap {
	data := map[string]string{}
	for _, file := range job.Files {
		data[file.Name] = file.Contents
	}
	immutable := true
	return &corev1.ConfigMap{
		ObjectMeta: metav1.ObjectMeta{
			Name:      identifier,
			Namespace: s.podConfig.Namespace,
			// failed to create configmap REASON: ConfigMap "opslevel-job-3163545-1734383310" is invalid: metadata.ownerReferences.uid: Invalid value: "": uid must not be empty
			//OwnerReferences: []metav1.OwnerReference{
			//	{
			//		APIVersion: "v1",
			//		Kind:       "Pod",
			//		Name:       identifier,
			//	},
			//},
		},
		Immutable: &immutable,
		Data:      data,
	}
}

func (s *JobRunner) getPBDObject(identifier string, selector *metav1.LabelSelector) *policyv1.PodDisruptionBudget {
	maxUnavailable := intstr.Parse("0")
	return &policyv1.PodDisruptionBudget{
		ObjectMeta: metav1.ObjectMeta{
			Name:      identifier,
			Namespace: s.podConfig.Namespace,
			//OwnerReferences: []metav1.OwnerReference{
			//	{
			//		APIVersion: "v1",
			//		Kind:       "Pod",
			//		Name:       identifier,
			//	},
			//},
		},
		Spec: policyv1.PodDisruptionBudgetSpec{
			MaxUnavailable: &maxUnavailable,
			Selector:       selector,
		},
	}
}

func executable() *int32 {
	value := int32(511)
	return &value
}

func (s *JobRunner) getPodObject(identifier string, labels map[string]string, job opslevel.RunnerJob) *corev1.Pod {
	// TODO: Allow configuration of Pod Command

	podSecurityContext := *s.podConfig.SecurityContext.DeepCopy()
	if s.podConfig.AgentMode {
		// Agent mode jobs need root for the Docker daemon. Default RunAsUser and
		// FSGroup to 0 only when the pod config leaves them unset, so configured
		// values (e.g. fsGroup for volume ownership) are kept.
		if podSecurityContext.RunAsUser == nil {
			runAsUser := int64(0)
			podSecurityContext.RunAsUser = &runAsUser
		}
		if podSecurityContext.FSGroup == nil {
			fsGroup := int64(0)
			podSecurityContext.FSGroup = &fsGroup
		}
	}

	containerSecurityContext := s.podConfig.ContainerSecurityContext.DeepCopy()
	if s.podConfig.AgentMode {
		// Agent mode jobs need privileged mode for creating containers within container
		privileged := true
		if containerSecurityContext == nil {
			containerSecurityContext = &corev1.SecurityContext{}
		}
		containerSecurityContext.Privileged = &privileged
	}

	initContainers := []corev1.Container{
		{
			Name:            ContainerNameHelper,
			Image:           s.podConfig.helperImage(),
			ImagePullPolicy: s.podConfig.PullPolicy,
			Resources:       s.podConfig.Resources,
			SecurityContext: containerSecurityContext.DeepCopy(),
			Command: []string{
				"cp",
				"/opslevel-runner",
				"/mount",
			},
			VolumeMounts: []corev1.VolumeMount{
				{
					Name:      "shared",
					ReadOnly:  false,
					MountPath: "/mount",
				},
			},
		},
	}

	// Must stay ahead of every container that runs the job's own commands.
	if s.podConfig.WaitForNetworkPolicy {
		initContainers = append(initContainers, corev1.Container{
			Name:            ContainerNameNetworkPolicy,
			Image:           s.podConfig.helperImage(),
			ImagePullPolicy: s.podConfig.PullPolicy,
			Resources:       s.podConfig.Resources,
			SecurityContext: containerSecurityContext.DeepCopy(),
			Command:         []string{"/opslevel-runner", WaitForNetworkPolicyCommand},
		})
	}

	if len(job.InitCommands) > 0 {
		initContainers = append(initContainers, s.getInitContainer(job, containerSecurityContext.DeepCopy()))
	}

	return &corev1.Pod{
		ObjectMeta: metav1.ObjectMeta{
			Name:        identifier,
			Namespace:   s.podConfig.Namespace,
			Labels:      s.podConfig.podLabels(labels),
			Annotations: s.podConfig.Annotations,
		},
		Spec: corev1.PodSpec{
			TerminationGracePeriodSeconds: &s.podConfig.TerminationGracePeriodSeconds,
			RestartPolicy:                 corev1.RestartPolicyNever,
			SecurityContext:               &podSecurityContext,
			ServiceAccountName:            s.podConfig.ServiceAccountName,
			NodeSelector:                  s.podConfig.NodeSelector,
			DNSPolicy:                     s.podConfig.DNSPolicy,
			RuntimeClassName:              s.podConfig.runtimeClassName(),
			Tolerations:                   s.podConfig.Tolerations,
			ActiveDeadlineSeconds:         s.podConfig.activeDeadlineSeconds(),
			AutomountServiceAccountToken:  s.podConfig.AutomountServiceAccountToken,
			InitContainers:                initContainers,
			Containers: []corev1.Container{
				{
					Name:            ContainerNameJob,
					Image:           s.podConfig.jobImage(job.Image),
					ImagePullPolicy: s.podConfig.jobPullPolicy(),
					Command: []string{
						"/bin/sh",
						"-c",
						fmt.Sprintf("sleep %d", s.podConfig.Lifetime),
					},
					Resources:       s.podConfig.Resources,
					Env:             s.getPodEnv(job.Variables, opslevel.RunnerJobVariableScopeMain),
					SecurityContext: containerSecurityContext.DeepCopy(),
					VolumeMounts: []corev1.VolumeMount{
						{
							Name:      "scripts",
							ReadOnly:  true,
							MountPath: "/opslevel",
						},
						{
							Name:      "shared",
							ReadOnly:  true,
							MountPath: "/mount",
						},
						{
							Name:      "workspace",
							ReadOnly:  false,
							MountPath: s.podConfig.WorkingDir,
						},
					},
				},
			},
			Volumes: []corev1.Volume{
				{
					Name: "scripts",
					VolumeSource: corev1.VolumeSource{
						ConfigMap: &corev1.ConfigMapVolumeSource{
							LocalObjectReference: corev1.LocalObjectReference{
								Name: identifier,
							},
							DefaultMode: executable(),
						},
					},
				},
				{
					Name: "shared",
					VolumeSource: corev1.VolumeSource{
						EmptyDir: &corev1.EmptyDirVolumeSource{},
					},
				},
				{
					Name: "workspace",
					VolumeSource: corev1.VolumeSource{
						EmptyDir: &corev1.EmptyDirVolumeSource{},
					},
				},
			},
		},
	}
}

// getInitContainer assembles a container that runs job.InitCommands before the
// main job container starts. It shares the `workspace` emptyDir with the main
// container at WorkingDir, so anything written here (e.g. a cloned repo) is
// visible to the main container. Only variables scoped to "init" or unscoped
// reach this container — variables scoped to "main" do not.
func (s *JobRunner) getInitContainer(job opslevel.RunnerJob, securityContext *corev1.SecurityContext) corev1.Container {
	image := job.InitImage
	if image == "" {
		image = job.Image
	}
	workingDirectory := path.Join(s.podConfig.WorkingDir, string(job.Id))
	commands := append(
		[]string{
			fmt.Sprintf("mkdir -p %s", workingDirectory),
			fmt.Sprintf("cd %s", workingDirectory),
			"set -xv",
		},
		job.InitCommands...,
	)
	return corev1.Container{
		Name:            ContainerNameInit,
		Image:           image,
		ImagePullPolicy: corev1.PullIfNotPresent,
		Command: []string{
			s.podConfig.Shell,
			"-e",
			"-c",
			strings.Join(commands, ";\n"),
		},
		Resources:       s.podConfig.Resources,
		Env:             s.getPodEnv(job.Variables, opslevel.RunnerJobVariableScopeInit),
		SecurityContext: securityContext,
		VolumeMounts: []corev1.VolumeMount{
			{
				Name:      "scripts",
				ReadOnly:  true,
				MountPath: "/opslevel",
			},
			{
				Name:      "workspace",
				ReadOnly:  false,
				MountPath: s.podConfig.WorkingDir,
			},
		},
	}
}

// TODO: Remove all usages of "Viper" they should be passed in at JobRunner configuration time
func (s *JobRunner) Run(ctx context.Context, job opslevel.RunnerJob, stdout, stderr *SafeBuffer) JobOutcome {
	id := string(job.Id)
	// Once we get off "the old API" method of runner we can circle back around to this
	// and fix it to generate safe pod names since k8s has limitations.
	var identifier string
	switch viper.GetString("mode") {
	case "faktory":
		identifier = fmt.Sprintf("opslevel-job-%s-%d", job.Id, time.Now().Unix())
	case "api":
		identifier = fmt.Sprintf("opslevel-job-%s-%d", job.Number(), time.Now().Unix())
	}
	runnerIdentifier := fmt.Sprintf("runner-%s", s.runnerId)
	labels := map[string]string{
		"app.kubernetes.io/instance":   identifier,
		"app.kubernetes.io/managed-by": runnerIdentifier,
	}
	labelSelector, err := CreateLabelSelector(labels)
	if err != nil {
		return JobOutcome{
			Message: fmt.Sprintf("failed to create label selector REASON: %s", err),
			Outcome: opslevel.RunnerJobOutcomeEnumFailed,
		}
	}
	// Descriptive labels for observability (e.g. DataDog podLabelsAsTags), so
	// running pods can be filtered by account/job/mode without parsing the pod
	// name. Added after building the selector so they stay out of the PDB
	// selector, which the instance label already makes unique.
	//
	// Each label is stamped in both its prefixed long form (stable, ideal for
	// DataDog podLabelsAsTags) and a short form for terse CLI filtering
	// (e.g. `kubectl get pods -l accountID=XXX`).

	// app.kubernetes.io/name is the well-known Kubernetes label for the name of
	// the application; every job pod is an instance of "opslevel-job".
	labels["app.kubernetes.io/name"] = "opslevel-job"
	// mode is the runner backend the job came from: "api" or "faktory".
	labels["opslevel.com/mode"] = viper.GetString("mode")
	labels["mode"] = viper.GetString("mode")
	// job-id is the OpsLevel job identifier (one value per job).
	labels["opslevel.com/job-id"] = id
	labels["jobID"] = id
	// Variable keys arrive uppercased/sanitized by the OpsLevel API (see
	// RunnerJobType#format_key_as_valid_env_var_name), so match the uppercase key.
	if accountId := getRunnerJobVariable(job.Variables, "ACCOUNT_ID"); accountId != "" {
		// account-id is the OpsLevel account the job belongs to.
		labels["opslevel.com/account-id"] = accountId
		labels["accountID"] = accountId
	}
	if jobType := getRunnerJobVariable(job.Variables, "JOB_TYPE"); jobType != "" {
		// job-type is the job's kind / template slug (e.g. "repo_grep_v1").
		labels["opslevel.com/job-type"] = jobType
		labels["jobType"] = jobType
	}
	// TODO: manage pods based on image for re-use?
	cfgMap, err := s.CreateConfigMap(ctx, s.getConfigMapObject(identifier, job))
	if err != nil {
		return JobOutcome{
			Message: fmt.Sprintf("failed to create configmap REASON: %s", err),
			Outcome: opslevel.RunnerJobOutcomeEnumFailed,
		}
	}
	defer s.DeleteConfigMap(context.Background(), cfgMap) // Use Background for cleanup to ensure it completes

	pdb, err := s.CreatePDB(ctx, s.getPBDObject(identifier, labelSelector))
	if err != nil {
		return JobOutcome{
			Message: fmt.Sprintf("failed to create pod disruption budget REASON: %s", err),
			Outcome: opslevel.RunnerJobOutcomeEnumFailed,
		}
	}
	defer s.DeletePDB(context.Background(), pdb) // Use Background for cleanup to ensure it completes

	pod, err := s.CreatePod(ctx, s.getPodObject(identifier, labels, job))
	if err != nil {
		return JobOutcome{
			Message: fmt.Sprintf("failed to create pod REASON: %s", err),
			Outcome: opslevel.RunnerJobOutcomeEnumFailed,
		}
	}
	defer s.DeletePod(context.Background(), pod) // Use Background for cleanup to ensure it completes

	timeout := time.Second * time.Duration(viper.GetInt("job-pod-max-wait"))
	waitErr := s.WaitForPod(ctx, pod, timeout)
	if waitErr != nil {
		// TODO: get pod status or status message?
		return JobOutcome{
			Message: podNotReadyMessage(timeout, waitErr),
			Outcome: opslevel.RunnerJobOutcomeEnumPodTimeout,
		}
	}

	workingDirectory := path.Join(s.podConfig.WorkingDir, id)
	commands := append([]string{fmt.Sprintf("mkdir -p %s", workingDirectory), fmt.Sprintf("cd %s", workingDirectory), "set -xv"}, job.Commands...)
	runErr := s.Exec(ctx, stdout, stderr, pod, pod.Spec.Containers[0].Name, s.podConfig.Shell, "-e", "-c", strings.Join(commands, ";\n"))
	if runErr != nil {
		return JobOutcome{
			Message: fmt.Sprintf("pod execution failed REASON: %s %s", strings.TrimSuffix(stderr.String(), "\n"), runErr),
			Outcome: opslevel.RunnerJobOutcomeEnumFailed,
		}
	}

	return JobOutcome{
		Message: "",
		Outcome: opslevel.RunnerJobOutcomeEnumSuccess,
	}
}

func CreateLabelSelector(labels map[string]string) (*metav1.LabelSelector, error) {
	var selectors []string
	for key, value := range labels {
		selectors = append(selectors, fmt.Sprintf("%s=%s", key, value))
	}
	labelSelector, err := metav1.ParseToLabelSelector(strings.Join(selectors, ","))
	return labelSelector, err
}

func GetKubernetesConfig() (*rest.Config, error) {
	loadingRules := clientcmd.NewDefaultClientConfigLoadingRules()
	configOverrides := &clientcmd.ConfigOverrides{}
	config, err := clientcmd.NewNonInteractiveDeferredLoadingClientConfig(loadingRules, configOverrides).ClientConfig()
	if err != nil {
		return nil, err
	}
	config.QPS = float32(viper.GetInt("k8s-api-qps"))
	config.Burst = viper.GetInt("k8s-api-burst")
	config.Timeout = time.Second * time.Duration(viper.GetInt("job-pod-exec-max-wait"))
	return config, nil
}

func (s *JobRunner) ExecWithConfig(ctx context.Context, config JobConfig) error {
	req := s.clientset.CoreV1().RESTClient().Post().
		Resource("pods").
		Name(config.PodName).
		Namespace(config.Namespace).
		SubResource("exec").
		Param("container", config.ContainerName)
	req.VersionedParams(&corev1.PodExecOptions{
		Container: config.ContainerName,
		Command:   config.Command,
		Stdin:     config.Stdin != nil,
		Stdout:    config.Stdout != nil,
		Stderr:    config.Stderr != nil,
		TTY:       false,
	}, scheme.ParameterCodec)
	s.logger.Debug().Msgf("Execing pod %s/%s ...", config.Namespace, config.PodName)
	s.logger.Trace().Msgf("ExecWithOptions: execute(POST %s)", req.URL())
	exec, err := remotecommand.NewSPDYExecutor(s.config, "POST", req.URL())
	if err != nil {
		return err
	}
	return exec.StreamWithContext(ctx, remotecommand.StreamOptions{
		Stdin:  config.Stdin,
		Stdout: config.Stdout,
		Stderr: config.Stderr,
		Tty:    false,
	})
}

func (s *JobRunner) Exec(ctx context.Context, stdout, stderr *SafeBuffer, pod *corev1.Pod, containerName string, cmd ...string) error {
	return s.ExecWithConfig(ctx, JobConfig{
		Command:       cmd,
		Namespace:     pod.Namespace,
		PodName:       pod.Name,
		ContainerName: containerName,
		Stdin:         nil,
		Stdout:        stdout,
		Stderr:        stderr,
	})
}

func (s *JobRunner) CreateConfigMap(ctx context.Context, config *corev1.ConfigMap) (*corev1.ConfigMap, error) {
	s.logger.Trace().Msgf("Creating configmap %s/%s ...", config.Namespace, config.Name)
	return s.clientset.CoreV1().ConfigMaps(config.Namespace).Create(ctx, config, metav1.CreateOptions{})
}

func (s *JobRunner) CreatePDB(ctx context.Context, config *policyv1.PodDisruptionBudget) (*policyv1.PodDisruptionBudget, error) {
	s.logger.Trace().Msgf("Creating pod disruption budget %s/%s ...", config.Namespace, config.Name)
	return s.clientset.PolicyV1().PodDisruptionBudgets(config.Namespace).Create(ctx, config, metav1.CreateOptions{})
}

func (s *JobRunner) CreatePod(ctx context.Context, config *corev1.Pod) (*corev1.Pod, error) {
	s.logger.Trace().Msgf("Creating pod %s/%s ...", config.Namespace, config.Name)
	return s.clientset.CoreV1().Pods(config.Namespace).Create(ctx, config, metav1.CreateOptions{})
}

func (s *JobRunner) isPodInDesiredState(podConfig *corev1.Pod) wait.ConditionWithContextFunc {
	return func(ctx context.Context) (bool, error) {
		pod, err := s.clientset.CoreV1().Pods(podConfig.Namespace).Get(ctx, podConfig.Name, metav1.GetOptions{})
		if err != nil {
			return false, err
		}
		switch pod.Status.Phase {
		case corev1.PodRunning:
			return true, nil
		case corev1.PodFailed, corev1.PodSucceeded:
			for _, status := range pod.Status.InitContainerStatuses {
				if terminated := status.State.Terminated; terminated != nil && terminated.ExitCode != 0 {
					return false, &InitContainerFailedError{Name: status.Name, ExitCode: terminated.ExitCode}
				}
			}
			return false, fmt.Errorf("pod ran to completion")
		}
		return false, nil
	}
}

// InitContainerFailedError means the job pod stopped before the job could start,
// because one of its init containers exited with an error.
type InitContainerFailedError struct {
	Name     string
	ExitCode int32
}

func (e *InitContainerFailedError) Error() string {
	return fmt.Sprintf("init container %q exited with code %d", e.Name, e.ExitCode)
}

// podNotReadyMessage keeps the pod_timeout outcome either way, so callers retry
// it as before, but only blames the wait when the wait is what ran out.
func podNotReadyMessage(timeout time.Duration, err error) string {
	var initErr *InitContainerFailedError
	if errors.As(err, &initErr) {
		return fmt.Sprintf("pod failed before the job started REASON: %s", initErr)
	}
	return fmt.Sprintf("pod was not ready in %v REASON: %s", timeout, err)
}

func (s *JobRunner) WaitForPod(ctx context.Context, podConfig *corev1.Pod, timeout time.Duration) error {
	s.logger.Debug().Msgf("Waiting for pod %s/%s to be ready in %s ...", podConfig.Namespace, podConfig.Name, timeout)
	waitCtx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	return wait.PollUntilContextTimeout(waitCtx, time.Second, timeout, false, s.isPodInDesiredState(podConfig))
}

func (s *JobRunner) DeleteConfigMap(ctx context.Context, config *corev1.ConfigMap) {
	if config == nil {
		return
	}
	s.logger.Trace().Msgf("Deleting configmap %s/%s ...", config.Namespace, config.Name)
	err := s.clientset.CoreV1().ConfigMaps(config.Namespace).Delete(ctx, config.Name, metav1.DeleteOptions{})
	if err != nil {
		s.logger.Error().Err(err).Msgf("received error on ConfigMap deletion")
	}
}

func (s *JobRunner) DeletePDB(ctx context.Context, config *policyv1.PodDisruptionBudget) {
	if config == nil {
		return
	}
	s.logger.Trace().Msgf("Deleting pod disruption budget %s/%s ...", config.Namespace, config.Name)
	err := s.clientset.PolicyV1().PodDisruptionBudgets(config.Namespace).Delete(ctx, config.Name, metav1.DeleteOptions{})
	if err != nil {
		s.logger.Error().Err(err).Msgf("received error on PDB deletion")
	}
}

func (s *JobRunner) DeletePod(ctx context.Context, config *corev1.Pod) {
	if config == nil {
		return
	}
	s.logger.Trace().Msgf("Deleting pod %s/%s ...", config.Namespace, config.Name)
	err := s.clientset.CoreV1().Pods(config.Namespace).Delete(ctx, config.Name, metav1.DeleteOptions{})
	if err != nil {
		s.logger.Error().Err(err).Msgf("received error on Pod deletion")
	}
}
