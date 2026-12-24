package pkg

import (
	"context"
	"errors"
	"net"
	"os"
	"syscall"
	"testing"
	"time"

	"github.com/rocktavious/autopilot/v2023"
)

func TestWaitForNetworkPolicy(t *testing.T) {
	timedOut := &net.OpError{Op: "dial", Err: os.ErrDeadlineExceeded}
	refused := &net.OpError{Op: "dial", Err: syscall.ECONNREFUSED}

	// Each case lists the dial results in order; the last one repeats.
	cases := map[string]struct {
		results []error
		dials   int
		blocked bool
	}{
		"already enforced":                       {results: []error{timedOut}, dials: 3, blocked: true},
		"enforced after a while":                 {results: []error{nil, nil, timedOut}, dials: 5, blocked: true},
		"one timeout is not enough":              {results: []error{timedOut, nil, timedOut}, dials: 5, blocked: true},
		"refused means it was reached":           {results: []error{refused, timedOut}, dials: 4, blocked: true},
		"never enforced":                         {results: []error{nil}},
		"never enforced, with nothing listening": {results: []error{refused}},
	}
	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			// Arrange
			ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
			defer cancel()
			dials := 0
			dial := func(context.Context, string, string) (net.Conn, error) {
				err := tc.results[min(dials, len(tc.results)-1)]
				dials++
				if err != nil {
					return nil, err
				}
				client, server := net.Pipe()
				_ = server.Close()
				return client, nil
			}

			// Act
			err := waitForNetworkPolicy(ctx, "10.0.0.1:443", dial, time.Millisecond)

			// Assert
			if tc.blocked {
				autopilot.Ok(t, err)
				autopilot.Equals(t, tc.dials, dials)
			} else {
				autopilot.Equals(t, true, errors.Is(err, context.DeadlineExceeded))
			}
		})
	}
}
