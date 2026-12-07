# Schedule: pause on failure

This sample shows how a Schedule can pause itself when a run fails, so it stops starting new runs until
someone fixes the problem and unpauses it.

The Schedule runs `BackupWorkflow` every 5 seconds with `PauseOnFailure: true`. It starts with a bucket name
that doesn't exist, so the starter shows this sequence:

1. The first run fails with `bucket not found`.
2. The Schedule pauses itself. Its note names the failed run.
3. The starter updates the Schedule's Workflow argument to a bucket that exists, then unpauses it.
4. The next runs complete.

A run pauses the Schedule only if it fails or times out. Canceled and terminated runs don't pause it, and
neither do runs started with the `SCHEDULE_OVERLAP_POLICY_ALLOW_ALL` overlap policy.

This pauses the Schedule itself, not its Workflows: it stops starting new runs, but doesn't affect runs
already in progress. Workflows and Activities have their own (experimental) pause commands.

### Steps to run this sample

1. Run a [Temporal service](https://github.com/temporalio/samples-go/tree/main/#how-to-use).
2. Run the following command to start the worker:
```
go run schedule/pause-on-failure/worker/main.go
```
3. Run the following command to create the Schedule. It prints each step and each run's outcome, then
   deletes the Schedule:
```
go run schedule/pause-on-failure/starter/main.go
```
