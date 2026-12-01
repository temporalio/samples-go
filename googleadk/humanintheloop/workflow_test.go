package humanintheloop_test

import (
	"context"
	"iter"
	"sync"
	"testing"
	"time"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/temporal"
	"go.temporal.io/sdk/testsuite"

	"google.golang.org/adk/v2/model"

	"go.temporal.io/googleadk"

	humanintheloop "github.com/temporalio/samples-go/googleadk/humanintheloop"
)

// scriptedModelFactory returns a ModelFactory yielding a single shared FakeModel
// so its scripted responses advance turn by turn across Activity invocations.
func scriptedModelFactory(responses ...*model.LLMResponse) googleadk.ModelFactory {
	fm := googleadk.NewFakeModel(responses...)
	return func(context.Context, string) (model.LLM, error) { return fm, nil }
}

type recordingModel struct {
	*googleadk.FakeModel
	mu       sync.Mutex
	requests []*model.LLMRequest
}

func (m *recordingModel) GenerateContent(ctx context.Context, req *model.LLMRequest, stream bool) iter.Seq2[*model.LLMResponse, error] {
	m.mu.Lock()
	m.requests = append(m.requests, req)
	m.mu.Unlock()
	return m.FakeModel.GenerateContent(ctx, req, stream)
}

// TestApprovalWorkflow proves the durable human-in-the-loop wait: the agent calls
// the sensitive delete_resource tool, which pauses the workflow awaiting a human
// decision. A delayed callback delivers an approval via the real Temporal signal
// (googleadk.ConfirmationSignalName), after which the workflow resumes and the
// delete runs. This exercises the actual signal round-trip, not a two-pass loop.
func TestApprovalWorkflow(t *testing.T) {
	for _, cancel := range []bool{false, true} {
		name := "approved"
		if cancel {
			name = "cancelled while awaiting approval"
		}
		t.Run(name, func(t *testing.T) {
			var s testsuite.WorkflowTestSuite
			env := s.NewTestWorkflowEnvironment()

			env.RegisterWorkflow(humanintheloop.ApprovalWorkflow)

			// Scripted model: turn 1 (before approval) calls delete_resource; turn 2
			// (after the resume) produces the final text confirming the delete.
			acts, err := googleadk.NewActivities(googleadk.Config{
				Models: map[string]googleadk.ModelFactory{
					humanintheloop.ModelName: scriptedModelFactory(
						googleadk.FunctionCallResponse("call-1", humanintheloop.DeleteToolName, map[string]any{"resource": "prod-db"}),
						googleadk.TextResponse("Deleted prod-db."),
					),
				},
			})
			require.NoError(t, err)
			env.RegisterActivityWithOptions(acts.InvokeModel, activity.RegisterOptions{Name: googleadk.InvokeModelActivityName})

			// Approve after a delay, via the real signal the workflow blocks on. Until this
			// fires the workflow is durably waiting; the delete cannot have run yet.
			env.RegisterDelayedCallback(func() {
				value, err := env.QueryWorkflow(humanintheloop.PendingConfirmationsQuery)
				require.NoError(t, err)
				var pending []googleadk.PendingConfirmation
				require.NoError(t, value.Get(&pending))
				require.Len(t, pending, 1)
				if cancel {
					env.CancelWorkflow()
				} else {
					env.SignalWorkflow(googleadk.ConfirmationSignalName, googleadk.ConfirmationDecision{FunctionCallID: pending[0].FunctionCallID, Confirmed: true})
				}
			}, time.Second)

			env.ExecuteWorkflow(humanintheloop.ApprovalWorkflow, "Please delete the resource named prod-db.")

			require.True(t, env.IsWorkflowCompleted())
			if cancel {
				require.True(t, temporal.IsCanceledError(env.GetWorkflowError()))
				return
			}
			require.NoError(t, env.GetWorkflowError())

			var res humanintheloop.Result
			require.NoError(t, env.GetWorkflowResult(&res))
			assert.True(t, res.Approved, "the workflow must record the human's approval")
			// The final answer is produced only on the resumed pass — after approval.
			assert.Contains(t, res.Answer, "Deleted")
		})
	}
}

// TestApprovalWorkflowDenied proves denial also flows through: the human denies,
// the workflow records it, and the delete does not report success.
func TestApprovalWorkflowDenied(t *testing.T) {
	var s testsuite.WorkflowTestSuite
	env := s.NewTestWorkflowEnvironment()

	env.RegisterWorkflow(humanintheloop.ApprovalWorkflow)

	acts, err := googleadk.NewActivities(googleadk.Config{
		Models: map[string]googleadk.ModelFactory{
			humanintheloop.ModelName: scriptedModelFactory(
				googleadk.FunctionCallResponse("call-1", humanintheloop.DeleteToolName, map[string]any{"resource": "prod-db"}),
				googleadk.TextResponse("Okay, I did not delete prod-db."),
			),
		},
	})
	require.NoError(t, err)
	env.RegisterActivityWithOptions(acts.InvokeModel, activity.RegisterOptions{Name: googleadk.InvokeModelActivityName})

	var callbacks int
	// Ignore a stale approval, then accept a denial for the queried ID.
	env.RegisterDelayedCallback(func() {
		callbacks++
		env.SignalWorkflow(googleadk.ConfirmationSignalName, map[string]any{"FunctionCallID": "stale", "Confirmed": true})
	}, time.Second)
	env.RegisterDelayedCallback(func() {
		callbacks++
		value, err := env.QueryWorkflow(humanintheloop.PendingConfirmationsQuery)
		require.NoError(t, err)
		var pending []googleadk.PendingConfirmation
		require.NoError(t, value.Get(&pending))
		require.Len(t, pending, 1)
		env.SignalWorkflow(googleadk.ConfirmationSignalName, map[string]any{"FunctionCallID": pending[0].FunctionCallID, "Confirmed": false})
	}, 2*time.Second)

	env.ExecuteWorkflow(humanintheloop.ApprovalWorkflow, "Please delete the resource named prod-db.")

	require.True(t, env.IsWorkflowCompleted())
	assert.Equal(t, 2, callbacks, "both signals must be delivered before the workflow finishes")
	require.NoError(t, env.GetWorkflowError())

	var res humanintheloop.Result
	require.NoError(t, env.GetWorkflowResult(&res))
	assert.False(t, res.Approved, "the workflow must record the human's denial")
}

// TestApprovalWorkflowTwoConfirmations checks decisions in one or two rounds,
// including malformed, missing-ID, and duplicate signals and actual tool results.
func TestApprovalWorkflowTwoConfirmations(t *testing.T) {
	for _, tc := range []struct {
		name         string
		prodApproved bool
		sequential   bool
	}{
		{name: "both approved", prodApproved: true},
		{name: "denied then approved", prodApproved: false},
		{name: "two rounds approved", prodApproved: true, sequential: true},
		{name: "two rounds denied then approved", prodApproved: false, sequential: true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			var s testsuite.WorkflowTestSuite
			env := s.NewTestWorkflowEnvironment()
			env.RegisterWorkflow(humanintheloop.ApprovalWorkflow)

			first := googleadk.FunctionCallResponse("call-1", humanintheloop.DeleteToolName, map[string]any{"resource": "prod-db"})
			second := googleadk.FunctionCallResponse("call-2", humanintheloop.DeleteToolName, map[string]any{"resource": "staging-db"})
			responses := []*model.LLMResponse{first}
			if tc.sequential {
				responses = append(responses, second)
			} else {
				first.Content.Parts = append(first.Content.Parts, second.Content.Parts...)
			}
			responses = append(responses, googleadk.TextResponse("Decisions applied."))
			fm := &recordingModel{FakeModel: googleadk.NewFakeModel(responses...)}
			acts, err := googleadk.NewActivities(googleadk.Config{
				Models: map[string]googleadk.ModelFactory{
					humanintheloop.ModelName: func(context.Context, string) (model.LLM, error) { return fm, nil },
				},
			})
			require.NoError(t, err)
			env.RegisterActivityWithOptions(acts.InvokeModel, activity.RegisterOptions{Name: googleadk.InvokeModelActivityName})

			pending := func() []googleadk.PendingConfirmation {
				value, err := env.QueryWorkflow(humanintheloop.PendingConfirmationsQuery)
				require.NoError(t, err)
				var requests []googleadk.PendingConfirmation
				require.NoError(t, value.Get(&requests))
				return requests
			}
			var firstID string
			callbacks := 0
			initialPending := 2
			if tc.sequential {
				initialPending = 1
			}
			env.RegisterDelayedCallback(func() {
				callbacks++
				requests := pending()
				require.Len(t, requests, initialPending)
				assert.Equal(t, "prod-db", requests[0].OriginalCall.Args["resource"])
				assert.Equal(t, "Delete prod-db?", requests[0].Hint)
				// A failed decode must not lend its ID to the next signal.
				env.SignalWorkflow(googleadk.ConfirmationSignalName, map[string]any{
					"FunctionCallID": requests[len(requests)-1].FunctionCallID, "Confirmed": "no",
				})
				env.SignalWorkflow(googleadk.ConfirmationSignalName, map[string]any{"Confirmed": true})
			}, time.Second)
			env.RegisterDelayedCallback(func() {
				callbacks++
				requests := pending()
				require.Len(t, requests, initialPending)
				firstID = requests[0].FunctionCallID
				env.SignalWorkflow(googleadk.ConfirmationSignalName, googleadk.ConfirmationDecision{FunctionCallID: firstID, Confirmed: tc.prodApproved})
			}, 2*time.Second)
			env.RegisterDelayedCallback(func() {
				callbacks++
				requests := pending()
				require.Len(t, requests, 1)
				assert.Equal(t, "staging-db", requests[0].OriginalCall.Args["resource"])
				// A duplicate must neither answer staging-db nor change the first decision.
				env.SignalWorkflow(googleadk.ConfirmationSignalName, googleadk.ConfirmationDecision{FunctionCallID: firstID, Confirmed: !tc.prodApproved})
				// An ID-less approval must not answer the remaining request,
				// including when it came from the model's next turn.
				env.SignalWorkflow(googleadk.ConfirmationSignalName, map[string]any{"Confirmed": true})
			}, 3*time.Second)
			env.RegisterDelayedCallback(func() {
				callbacks++
				requests := pending()
				require.Len(t, requests, 1)
				env.SignalWorkflow(googleadk.ConfirmationSignalName, googleadk.ConfirmationDecision{FunctionCallID: requests[0].FunctionCallID, Confirmed: true})
			}, 4*time.Second)

			env.ExecuteWorkflow(humanintheloop.ApprovalWorkflow, "Please delete prod-db and staging-db.")
			require.True(t, env.IsWorkflowCompleted())
			require.NoError(t, env.GetWorkflowError())
			assert.Equal(t, 4, callbacks, "every scheduled signal and pending-request check must run")
			assert.Empty(t, pending())

			var res humanintheloop.Result
			require.NoError(t, env.GetWorkflowResult(&res))
			assert.Equal(t, tc.prodApproved, res.Approved)
			assert.Equal(t, "Decisions applied.", res.Answer)

			fm.mu.Lock()
			defer fm.mu.Unlock()
			modelCalls := 2
			if tc.sequential {
				modelCalls = 3
			}
			require.Len(t, fm.requests, modelCalls, "the model must resume only after each round's decisions")
			results := map[string]map[string]any{}
			for _, request := range fm.requests[1:] {
				for _, content := range request.Contents {
					for _, part := range content.Parts {
						if fr := part.FunctionResponse; fr != nil && fr.Name == humanintheloop.DeleteToolName {
							results[fr.ID] = fr.Response
						}
					}
				}
			}
			wantResults := map[string]map[string]any{
				"call-1": {"error": `error tool "delete_resource" call is rejected`},
				"call-2": {"status": "deleted", "resource": "staging-db"},
			}
			if tc.prodApproved {
				wantResults["call-1"] = map[string]any{"status": "deleted", "resource": "prod-db"}
			}
			assert.Equal(t, wantResults, results, "both approvals and denials must reach the model")
		})
	}
}
