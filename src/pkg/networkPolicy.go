package pkg

import (
	"context"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"time"
)

const (
	// WaitForNetworkPolicyCommand is the subcommand job pods run to wait.
	WaitForNetworkPolicyCommand = "wait-for-network-policy"

	networkPolicyDialTimeout = time.Second
	// A single timeout can be a dropped packet, so require several in a row.
	networkPolicyRequiredTimeouts = 3
)

type dialFunc func(ctx context.Context, network, address string) (net.Conn, error)

// WaitForNetworkPolicy blocks until connections to address time out, which is
// how a NetworkPolicy that denies it looks from inside the pod. Some CNIs allow
// all of a pod's traffic until they have programmed its policies.
//
// Any other result, including a refused connection, means packets are still
// getting through. It returns an error if ctx ends first. The address is an IP
// so that a slow DNS lookup can't pass for a blocked connection.
func WaitForNetworkPolicy(ctx context.Context, address netip.AddrPort) error {
	dialer := &net.Dialer{Timeout: networkPolicyDialTimeout}
	return waitForNetworkPolicy(ctx, address.String(), dialer.DialContext, networkPolicyDialTimeout)
}

func waitForNetworkPolicy(ctx context.Context, address string, dial dialFunc, interval time.Duration) error {
	timeouts := 0
	for timeouts < networkPolicyRequiredTimeouts {
		conn, err := dial(ctx, "tcp", address)
		if ctx.Err() != nil {
			return fmt.Errorf("network policy does not block %s: %w", address, ctx.Err())
		}
		var netErr net.Error
		if errors.As(err, &netErr) && netErr.Timeout() {
			timeouts++
			continue
		}
		timeouts = 0
		if err == nil {
			_ = conn.Close()
		}
		select {
		case <-ctx.Done():
		case <-time.After(interval):
		}
	}
	return nil
}
