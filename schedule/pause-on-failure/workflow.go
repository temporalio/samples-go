package pauseonfailure

import (
	"context"
	"time"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/workflow"
)

// TaskQueue is the Task Queue the worker polls and the Schedule starts Workflows on.
const TaskQueue = "schedule-pause-on-failure"

// BackupWorkflow runs on a Schedule and uploads a backup to the given bucket.
func BackupWorkflow(ctx workflow.Context, bucket string) error {
	ctx = workflow.WithActivityOptions(ctx, workflow.ActivityOptions{
		StartToCloseTimeout: 10 * time.Second,
	})
	return workflow.ExecuteActivity(ctx, UploadBackup, bucket).Get(ctx, nil)
}

// UploadBackup is an Activity. It fails for any bucket other than "backups".
func UploadBackup(ctx context.Context, bucket string) error {
	if bucket != "backups" {
		// Retrying won't help, so fail the Workflow Execution right away.
		return temporal.NewNonRetryableApplicationError("bucket not found: "+bucket, "BucketNotFound", nil)
	}
	activity.GetLogger(ctx).Info("Uploaded backup", "Bucket", bucket)
	return nil
}
