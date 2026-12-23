package retryactivity

import (
	"context"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	commonpb "go.temporal.io/api/common/v1"
	enumspb "go.temporal.io/api/enums/v1"
	workflowservice "go.temporal.io/api/workflowservice/v1"
	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/testsuite"
	"go.temporal.io/sdk/worker"
)

func TestResetActivityAttemptRemainsVisible(t *testing.T) {
	const (
		taskQueue         = "retry-activity-reset-test"
		pollInterval      = 50 * time.Millisecond
		observationWindow = 500 * time.Millisecond
	)

	server, err := testsuite.StartDevServer(context.Background(), testsuite.DevServerOptions{})
	require.NoError(t, err)
	defer func() { _ = server.Stop() }()

	ctx, cancel := context.WithTimeout(context.Background(), 18*time.Second)
	defer cancel()

	c := server.Client()
	w := worker.New(c, taskQueue, worker.Options{})
	w.RegisterWorkflow(RetryWorkflow)
	// Remove the simulated work time so only the failure delay can keep attempt 1 visible.
	w.RegisterActivityWithOptions(func(ctx context.Context, firstTaskID, batchSize int, _ time.Duration) error {
		return BatchProcessingActivity(ctx, firstTaskID, batchSize, 0)
	}, activity.RegisterOptions{Name: "BatchProcessingActivity"})
	require.NoError(t, w.Start())
	defer w.Stop()

	run, err := c.ExecuteWorkflow(ctx, client.StartWorkflowOptions{TaskQueue: taskQueue}, RetryWorkflow)
	require.NoError(t, err)
	execution := &commonpb.WorkflowExecution{WorkflowId: run.GetID(), RunId: run.GetRunID()}

	var activityID string
	require.EventuallyWithT(t, func(check *assert.CollectT) {
		description, err := c.DescribeWorkflow(ctx, run.GetID(), run.GetRunID())
		require.NoError(check, err)
		require.Len(check, description.RawResponse.GetPendingActivities(), 1)
		pending := description.RawResponse.GetPendingActivities()[0]
		require.Greater(check, pending.GetAttempt(), int32(1))
		require.Equal(check, enumspb.PENDING_ACTIVITY_STATE_SCHEDULED, pending.GetState())
		activityID = pending.GetActivityId()
	}, 9*time.Second, pollInterval)

	_, err = c.WorkflowService().PauseActivity(ctx, &workflowservice.PauseActivityRequest{
		Namespace: "default",
		Execution: execution,
		Activity:  &workflowservice.PauseActivityRequest_Id{Id: activityID},
	})
	require.NoError(t, err)
	description, err := c.DescribeWorkflow(ctx, run.GetID(), run.GetRunID())
	require.NoError(t, err)
	require.Len(t, description.RawResponse.GetPendingActivities(), 1)
	require.True(t, description.RawResponse.GetPendingActivities()[0].GetPaused())

	_, err = c.WorkflowService().ResetActivity(ctx, &workflowservice.ResetActivityRequest{
		Namespace: "default",
		Execution: execution,
		Activity:  &workflowservice.ResetActivityRequest_Id{Id: activityID},
	})
	require.NoError(t, err)

	var observedSince time.Time
	require.Eventually(t, func() bool {
		description, err := c.DescribeWorkflow(ctx, run.GetID(), run.GetRunID())
		if err != nil || len(description.RawResponse.GetPendingActivities()) != 1 {
			observedSince = time.Time{}
			return false
		}

		pending := description.RawResponse.GetPendingActivities()[0]
		if pending.GetState() != enumspb.PENDING_ACTIVITY_STATE_STARTED || pending.GetAttempt() != 1 {
			observedSince = time.Time{}
			return false
		}
		if observedSince.IsZero() {
			observedSince = time.Now()
		}
		return time.Since(observedSince) >= observationWindow
	}, 5*time.Second, pollInterval, "attempt 1 should stay visible after reset while the activity is running")

	require.EventuallyWithT(t, func(check *assert.CollectT) {
		description, err := c.DescribeWorkflow(ctx, run.GetID(), run.GetRunID())
		require.NoError(check, err)
		require.Len(check, description.RawResponse.GetPendingActivities(), 1)
		pending := description.RawResponse.GetPendingActivities()[0]
		require.Greater(check, pending.GetAttempt(), int32(1))
		require.Equal(check, "some retryable error", pending.GetLastFailure().GetMessage())
	}, 7*time.Second, pollInterval)
}
