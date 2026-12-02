### Google ADK human-in-the-loop (durable approval)

A **human-in-the-loop** Google ADK agent running durably on Temporal with the
[`googleadk`](https://pkg.go.dev/go.temporal.io/googleadk) integration. The agent has
a sensitive `delete_resource` function tool that must
not run without a human's approval.

How it works:

1. The model calls `delete_resource`. On its **first** invocation the tool sees
   `ctx.ToolConfirmation() == nil`, calls `ctx.RequestConfirmation("Delete …?", nil)`,
   and returns without doing the delete — so ADK pauses the agent.
2. `ApprovalWorkflow` detects the pause via `googleadk.PendingConfirmations` and
   **durably blocks on a Temporal signal** (`googleadk.ConfirmationSignalName`,
   read with `workflow.GetSignalChannel`) carrying a
   `googleadk.ConfirmationDecision`.
3. Once every pending request has a decision, the workflow resumes the run with
   `googleadk.ConfirmationResponse(decisions...)`. ADK re-dispatches the approved
   tool calls and blocks those that were denied before the model takes another step.

**This is the differentiator: the wait for the human is durable.** The workflow
can sit blocked for minutes or days and survive worker restarts — no state is lost.
When the approval signal finally arrives, the agent resumes exactly where it paused.

### Notes

- **`delete_resource` runs in-workflow and only *simulates* the delete** (it returns
  a status map) to keep the demo deterministic. A real destructive operation does I/O
  and must not run in the workflow. Keep `deleteResource` as the confirmation
  gate. After approval, get the Workflow context with `googleadk.WorkflowContext(tctx)`
  and use `workflow.ExecuteActivity` to run the real delete with Activity retry
  and timeout options. The Activity receives `context.Context` and cannot call
  `RequestConfirmation` itself.
- **The workflow waits for all pending decisions before resuming.** ADK emits
  each confirmation request once, so the workflow keeps them until every request
  has a decision. Query `pending-confirmations` to see each request's
  `FunctionCallID`, tool arguments, and hint. Every decision must include its
  `FunctionCallID`, even when only one request remains. Malformed decisions and
  decisions with missing, unknown, or duplicate IDs are dropped with a warning.
- **`Result.Approved` is true only when at least one decision was received and
  every decision was an approval.** A later approval does not hide an earlier denial.

### Prerequisites

- A running [Temporal server](https://github.com/temporalio/samples-go/tree/main/#how-to-use)
  (e.g. `temporal server start-dev`).
- A Gemini API key from <https://aistudio.google.com/apikey>, exported worker-side.

### Steps to run this sample

1) Start a Temporal server (see prerequisites).

2) In a second terminal, start the worker:
```bash
export GEMINI_API_KEY=...
go run googleadk/humanintheloop/worker/main.go
```

3) In a third terminal, run the starter:
```bash
go run googleadk/humanintheloop/starter/main.go
```

The starter asks the agent to delete a resource; the workflow pauses awaiting
approval, and the starter queries pending requests and sends an approval signal
for each ID (via `client.SignalWorkflow`) to demonstrate the resume. It keeps
checking until the workflow completes, including later confirmation rounds.
In a real system the signal would come from an operator clicking "approve" in a
UI, possibly much later.

### Test without a live LLM

`workflow_test.go` scripts the model to call `delete_resource`, uses
`env.RegisterDelayedCallback` to deliver the approval through the **real** Temporal
signal, and asserts the delete completes only after approval (plus a denial case).
No API key or network needed:
```bash
go test ./googleadk/humanintheloop/...
```
