package cmd

import (
	"context"
	"net"
	"os"
	"time"

	"github.com/opslevel/opslevel-runner/pkg"
	"github.com/rs/zerolog/log"
	"github.com/spf13/cobra"
)

var waitForNetworkPolicyTimeout time.Duration

// waitForNetworkPolicyCmd runs inside job pods, as an init container, rather
// than in the runner itself.
var waitForNetworkPolicyCmd = &cobra.Command{
	Use:    pkg.WaitForNetworkPolicyCommand,
	Short:  "Wait until this pod's NetworkPolicy blocks the Kubernetes API",
	Hidden: true,
	Args:   cobra.NoArgs,
	Run: func(cmd *cobra.Command, args []string) {
		ctx, cancel := context.WithTimeout(context.Background(), waitForNetworkPolicyTimeout)
		defer cancel()

		address := net.JoinHostPort(os.Getenv("KUBERNETES_SERVICE_HOST"), os.Getenv("KUBERNETES_SERVICE_PORT"))
		start := time.Now()
		cobra.CheckErr(pkg.WaitForNetworkPolicy(ctx, address))
		log.Info().Msgf("Network policy enforced after %s", time.Since(start).Round(time.Millisecond))
	},
}

func init() {
	waitForNetworkPolicyCmd.Flags().DurationVar(&waitForNetworkPolicyTimeout, "timeout", 2*time.Minute, "How long to wait before failing.")
	rootCmd.AddCommand(waitForNetworkPolicyCmd)
}
