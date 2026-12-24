package cmd

import (
	"context"
	"testing"

	faktory "github.com/contribsys/faktory/client"
	worker "github.com/contribsys/faktory_worker_go"
	"github.com/opslevel/opslevel-go/v2026"
	"github.com/rocktavious/autopilot/v2023"
)

func TestExtractCustomExtraVars(t *testing.T) {
	// Arrange
	t.Setenv("FAKTORY_PROVIDER", "FAKTORY_URL")
	t.Setenv("FAKTORY_URL", "tcp://:example@localhost:7419")
	pool, err := faktory.NewPool(1)
	autopilot.Ok(t, err)
	faktoryJob := faktory.NewJob("legacy")
	faktoryJob.SetCustom("bid", "batch-1")
	faktoryJob.SetCustom("opslevel-runner-extra-vars", []map[string]any{
		{"key": "ACCOUNT_ID", "value": "1", "sensitive": true},
	})
	job := opslevel.RunnerJob{Id: "42"}

	// Act
	err = worker.NewTestExecutor(pool).Execute(faktoryJob, func(ctx context.Context, args ...any) error {
		return extractCustomExtraVars(worker.HelperFor(ctx), &job)
	})

	// Assert
	autopilot.Ok(t, err)
	autopilot.Equals(t, []opslevel.RunnerJobVariable{
		{Key: "ACCOUNT_ID", Value: "1", Sensitive: true},
		{Key: "FAKTORY_BATCH_ID", Value: "batch-1"},
		{Key: "RUNNER_JOB_ID", Value: "42"},
	}, job.Variables)
}
