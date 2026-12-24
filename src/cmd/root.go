package cmd

import (
	"errors"
	"os"
	"strings"

	"github.com/getsentry/sentry-go"

	"github.com/opslevel/opslevel-runner/pkg"
	"github.com/rs/zerolog"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
	"github.com/spf13/viper"
)

var cfgFile string

var rootCmd = &cobra.Command{
	Use:   "opslevel-runner",
	Short: "Opslevel Runner",
	Long:  `Opslevel Runner`,
}

func Execute(v, c, d string) {
	version = v
	commit = c
	date = d
	pkg.SetClientVersion(version)
	cobra.CheckErr(rootCmd.Execute())
}

func init() {
	rootCmd.PersistentFlags().StringVarP(&cfgFile, "config", "c", "./opslevel.yaml", "configuration options for the runner")
	rootCmd.PersistentFlags().String("api-url", "https://api.opslevel.com", "The OpsLevel API Url. Overrides environment variable 'OPSLEVEL_API_URL'")
	rootCmd.PersistentFlags().String("api-token", "", "The OpsLevel API Token. Overrides environment variable 'OPSLEVEL_API_TOKEN'")
	rootCmd.PersistentFlags().String("log-format", "TEXT", "overrides environment variable 'OPSLEVEL_LOG_FORMAT' (options [\"JSON\", \"TEXT\"])")
	rootCmd.PersistentFlags().String("log-level", "INFO", "overrides environment variable 'OPSLEVEL_LOG_LEVEL' (options [\"ERROR\", \"WARN\", \"INFO\", \"DEBUG\"])")
	rootCmd.PersistentFlags().Bool("scaling-enabled", false, "Enables built-in pod scaling for kubernetes environment, defaults to false for local development")

	rootCmd.PersistentFlags().Int("job-pod-max-wait", 60, "The max amount of time to wait for the job pod to become healthy.")
	rootCmd.PersistentFlags().Int("job-pod-exec-max-wait", 60, "The max amount of time to wait for a job pod exec command with no output before timing out.")
	rootCmd.PersistentFlags().Int("job-pod-max-lifetime", 3600, "The max amount of time a job pod can run for.")
	rootCmd.PersistentFlags().String("job-pod-namespace", "default", "The kubernetes namespace to create job pods in.")
	rootCmd.PersistentFlags().Int64("job-pod-requests-cpu", 1000, "The job pod resource requests cpu millicores.")
	rootCmd.PersistentFlags().Int64("job-pod-requests-memory", 1024, "The job pod resource requests in MB.")
	rootCmd.PersistentFlags().Int64("job-pod-requests-ephemeral-storage", 64, "The job pod resource requests ephemeral-storage in MB.")
	rootCmd.PersistentFlags().Int64("job-pod-limits-cpu", 1000, "The job pod resource limits cpu millicores.")
	rootCmd.PersistentFlags().Int64("job-pod-limits-memory", 1024, "The job pod resource limits in MB.")
	rootCmd.PersistentFlags().Int64("job-pod-limits-ephemeral-storage", 26624, "The job pod resource limits ephemeral-storage in MB.")
	rootCmd.PersistentFlags().String("job-pod-shell", "/bin/sh", "The job pod shell to use for commands run inside the pod.")
	rootCmd.PersistentFlags().String("job-pod-workdir", "/jobs", "The job pod working directory.")
	rootCmd.PersistentFlags().Int("job-pod-log-max-interval", 30, "The max amount of time between when pod logs are shipped to OpsLevel. Works in tandem with 'job-pod-log-max-size'")
	rootCmd.PersistentFlags().Int("job-pod-log-max-size", 1000000, "The max amount in bytes to buffer before pod logs are shipped to OpsLevel. Works in tandem with 'job-pod-log-max-interval'")
	rootCmd.PersistentFlags().Bool("job-agent-mode", false, "Enable agent mode with privileged security context for Container-in-Container support. WARNING: This grants elevated privileges and should only be enabled for trusted workloads.")
	rootCmd.PersistentFlags().String("job-pod-helper-image", "", "Override the helper init container image. Defaults to the published ECR image matching the runner version. Useful for local development with kind.")
	rootCmd.PersistentFlags().String("job-pod-image", "", "Override the image the job container runs. Defaults to the image from the job definition.")
	rootCmd.PersistentFlags().String("job-pod-runtime-class-name", "", "The RuntimeClass to run job pods under, ie 'kata-qemu' for VM isolation. Empty runs under the cluster default runtime with no VM boundary.")
	rootCmd.PersistentFlags().Int64("job-pod-active-deadline", 0, "The hard deadline in seconds after which the job pod is terminated by kubernetes. 0 leaves it unset.")
	rootCmd.PersistentFlags().String("job-pod-automount-service-account-token", "", "Whether to project a kubernetes API token into job pods (options [\"true\", \"false\"]). Empty leaves the namespace default in place.")
	rootCmd.PersistentFlags().Bool("job-pod-wait-for-network-policy", false, "Wait until the job pod's NetworkPolicy is enforced before running the job, and fail the job if it never is. Requires a NetworkPolicy that denies job pods access to the kubernetes API.")
	rootCmd.PersistentFlags().String("queue", "", "The queue this runner should process jobs from. Empty means the default queue.")

	rootCmd.PersistentFlags().Int("k8s-api-qps", 50, "The maximum sustained queries per second to the Kubernetes API server.")
	rootCmd.PersistentFlags().Int("k8s-api-burst", 100, "The maximum burst of queries to the Kubernetes API server.")

	rootCmd.PersistentFlags().String("runner-pod-name", "", "overrides environment variable 'RUNNER_POD_NAME'")
	rootCmd.PersistentFlags().String("runner-pod-namespace", "default", "The kubernetes namespace the runner pod is deployed in. Overrides environment variable 'RUNNER_POD_NAMESPACE'")
	rootCmd.PersistentFlags().String("runner-deployment", "runner", "The runner's kubernetes deployment name")
	rootCmd.PersistentFlags().Int("runner-min-replicas", 1, "The min replicas the runner leader should not scale below")
	rootCmd.PersistentFlags().Int("runner-max-replicas", 10, "The max replicas the runner leader should not scale above")

	viper.BindPFlags(rootCmd.PersistentFlags())
	viper.BindEnv("log-format", "OPSLEVEL_LOG_FORMAT")
	viper.BindEnv("log-level", "OPSLEVEL_LOG_LEVEL")
	viper.BindEnv("api-url", "OPSLEVEL_API_URL", "OPSLEVEL_APP_URL")
	viper.BindEnv("api-token", "OPSLEVEL_API_TOKEN")
	viper.BindEnv("scaling-enabled", "SCALING_ENABLED")

	viper.BindEnv("job-pod-max-wait", "OPSLEVEL_JOB_POD_MAX_WAIT")
	viper.BindEnv("job-pod-max-lifetime", "OPSLEVEL_JOB_POD_MAX_LIFETIME")
	viper.BindEnv("job-pod-namespace", "OPSLEVEL_JOB_POD_NAMESPACE")
	viper.BindEnv("job-pod-shell", "OPSLEVEL_JOB_POD_SHELL")
	viper.BindEnv("job-pod-workdir", "OPSLEVEL_JOB_POD_WORKDIR")
	viper.BindEnv("job-pod-log-max-interval", "OPSLEVEL_JOB_POD_LOG_MAX_INTERVAL")
	viper.BindEnv("job-pod-log-max-size", "OPSLEVEL_JOB_POD_LOG_MAX_SIZE")
	viper.BindEnv("job-agent-mode", "OPSLEVEL_JOB_AGENT_MODE")
	viper.BindEnv("job-pod-helper-image", "OPSLEVEL_JOB_POD_HELPER_IMAGE")
	viper.BindEnv("job-pod-image", "OPSLEVEL_JOB_POD_IMAGE")
	viper.BindEnv("job-pod-runtime-class-name", "OPSLEVEL_JOB_POD_RUNTIME_CLASS_NAME")
	viper.BindEnv("job-pod-active-deadline", "OPSLEVEL_JOB_POD_ACTIVE_DEADLINE")
	viper.BindEnv("job-pod-automount-service-account-token", "OPSLEVEL_JOB_POD_AUTOMOUNT_SERVICE_ACCOUNT_TOKEN")
	viper.BindEnv("job-pod-wait-for-network-policy", "OPSLEVEL_JOB_POD_WAIT_FOR_NETWORK_POLICY")
	viper.BindEnv("queue", "OPSLEVEL_QUEUE")

	viper.BindEnv("k8s-api-qps", "OPSLEVEL_K8S_API_QPS")
	viper.BindEnv("k8s-api-burst", "OPSLEVEL_K8S_API_BURST")

	viper.BindEnv("runner-pod-name", "RUNNER_POD_NAME")
	viper.BindEnv("runner-pod-namespace", "RUNNER_POD_NAMESPACE")
	viper.BindEnv("runner-deployment", "RUNNER_DEPLOYMENT")
	viper.BindEnv("runner-min-replicas", "RUNNER_MIN_REPLICAS")
	viper.BindEnv("runner-max-replicas", "RUNNER_MAX_REPLICAS")

	cobra.OnInitialize(initConfig)
}

func initConfig() {
	// Runs in job pods, which have no runner config or kubernetes credentials.
	if cmd, _, err := rootCmd.Find(os.Args[1:]); err == nil && cmd == waitForNetworkPolicyCmd {
		return
	}
	err := readConfig()
	cobra.CheckErr(err)
	setupLogging()
	if value, present := os.LookupEnv("SENTRY_DSN"); present {
		setupSentry(value)
	}
	pkg.LoadK8SClient()
}

func checkFileExists(filePath string) bool {
	_, err := os.Stat(filePath)
	return !errors.Is(err, os.ErrNotExist)
}

func readConfig() error {
	if cfgFile != "" {
		if cfgFile == "." {
			viper.SetConfigType("yaml")
			return viper.ReadConfig(os.Stdin)
		} else {
			if !checkFileExists(cfgFile) {
				if _, err := os.Create(cfgFile); err != nil {
					panic(err)
				}
			}
			viper.SetConfigFile(cfgFile)
		}
	} else {
		home, err := os.UserHomeDir()
		cobra.CheckErr(err)

		viper.SetConfigName("opslevel")
		viper.SetConfigType("yaml")
		viper.AddConfigPath(".")
		viper.AddConfigPath(home)
	}
	viper.SetEnvPrefix("OPSLEVEL")
	viper.AutomaticEnv()
	return viper.ReadInConfig()
}

func setupLogging() {
	logFormat := strings.ToLower(viper.GetString("log-format"))
	logLevel := strings.ToLower(viper.GetString("log-level"))

	zerolog.TimeFieldFormat = zerolog.TimeFormatUnix

	if logFormat == "text" {
		output := zerolog.ConsoleWriter{Out: os.Stderr}
		log.Logger = log.Output(output)
	}

	switch {
	case logLevel == "error":
		zerolog.SetGlobalLevel(zerolog.ErrorLevel)
	case logLevel == "warn":
		zerolog.SetGlobalLevel(zerolog.WarnLevel)
	case logLevel == "debug":
		zerolog.SetGlobalLevel(zerolog.DebugLevel)
	case logLevel == "trace":
		zerolog.SetGlobalLevel(zerolog.TraceLevel)
	default:
		zerolog.SetGlobalLevel(zerolog.InfoLevel)
	}
}

func setupSentry(dsn string) {
	err := sentry.Init(sentry.ClientOptions{
		Dsn: dsn,

		// Set TracesSampleRate to 1.0 to capture 100%
		// of transactions for performance monitoring.
		// We recommend adjusting this value in production,
		TracesSampleRate: 1.0,
	})
	if err != nil {
		log.Error().Msgf("sentry.Init: %s", err)
	}
}
