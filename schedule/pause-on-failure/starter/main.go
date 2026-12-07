package main

import (
	"context"
	"errors"
	"log"
	"time"

	"github.com/google/uuid"
	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/contrib/envconfig"

	pauseonfailure "github.com/temporalio/samples-go/schedule/pause-on-failure"
)

func main() {
	ctx := context.Background()
	// The client is a heavyweight object that should be created once per process.
	c, err := client.Dial(envconfig.MustLoadDefaultClientOptions())
	if err != nil {
		log.Fatalln("Unable to create client", err)
	}
	defer c.Close()

	// Create a Schedule that runs every 5s, with a bucket name that doesn't exist.
	// PauseOnFailure pauses the Schedule when a run fails or times out.
	scheduleHandle, err := c.ScheduleClient().Create(ctx, client.ScheduleOptions{
		ID: "schedule_pause_on_failure_" + uuid.NewString(),
		Spec: client.ScheduleSpec{
			Intervals: []client.ScheduleIntervalSpec{{Every: 5 * time.Second}},
		},
		PauseOnFailure: true,
		Action: &client.ScheduleWorkflowAction{
			ID:        "schedule_pause_on_failure_workflow_" + uuid.NewString(),
			Workflow:  pauseonfailure.BackupWorkflow,
			Args:      []interface{}{"missing-bucket"},
			TaskQueue: pauseonfailure.TaskQueue,
		},
	})
	if err != nil {
		log.Fatalln("Unable to create schedule", err)
	}
	defer func() {
		log.Println("Deleting schedule", "ScheduleID", scheduleHandle.GetID())
		if err := scheduleHandle.Delete(ctx); err != nil {
			log.Fatalln("Unable to delete schedule", err)
		}
	}()
	log.Println("Created schedule", "ScheduleID", scheduleHandle.GetID())

	// The first run fails, so the Schedule pauses itself.
	log.Println("Waiting for the first run to fail and pause the schedule")
	description := waitFor(ctx, scheduleHandle, func(d *client.ScheduleDescription) bool {
		return d.Schedule.State.Paused
	})
	log.Println("Schedule paused", "Note", description.Schedule.State.Note)

	// Fix the bucket name, then unpause the Schedule.
	err = scheduleHandle.Update(ctx, client.ScheduleUpdateOptions{
		DoUpdate: func(input client.ScheduleUpdateInput) (*client.ScheduleUpdate, error) {
			action, ok := input.Description.Schedule.Action.(*client.ScheduleWorkflowAction)
			if !ok {
				return nil, errors.New("schedule action is not a workflow action")
			}
			action.Args = []interface{}{"backups"}
			return &client.ScheduleUpdate{Schedule: &input.Description.Schedule}, nil
		},
	})
	if err != nil {
		log.Fatalln("Unable to update schedule", err)
	}
	err = scheduleHandle.Unpause(ctx, client.ScheduleUnpauseOptions{Note: "Fixed the bucket name"})
	if err != nil {
		log.Fatalln("Unable to unpause schedule", err)
	}
	log.Println("Fixed the bucket name and unpaused the schedule")

	// Wait for two more runs to finish.
	log.Println("Waiting for two more runs to finish")
	actions := description.Info.NumActions
	description = waitFor(ctx, scheduleHandle, func(d *client.ScheduleDescription) bool {
		return d.Info.NumActions >= actions+2 && len(d.Info.RunningWorkflows) == 0
	})

	// Print each run's outcome.
	for _, action := range description.Info.RecentActions {
		run := c.GetWorkflow(ctx, action.StartWorkflowResult.WorkflowID, action.StartWorkflowResult.FirstExecutionRunID)
		if err := run.Get(ctx, nil); err != nil {
			log.Println("Run failed", "WorkflowID", run.GetID(), "Error", err)
		} else {
			log.Println("Run completed", "WorkflowID", run.GetID())
		}
	}
}

// waitFor describes the Schedule every second until done returns true.
func waitFor(ctx context.Context, h client.ScheduleHandle, done func(*client.ScheduleDescription) bool) *client.ScheduleDescription {
	for {
		description, err := h.Describe(ctx)
		if err != nil {
			log.Fatalln("Unable to describe schedule", err)
		}
		if done(description) {
			return description
		}
		time.Sleep(time.Second)
	}
}
