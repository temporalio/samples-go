package multiagent_test

import (
	"context"
	"iter"
	"sync"
	"testing"

	"github.com/stretchr/testify/assert"
	"github.com/stretchr/testify/require"

	"go.temporal.io/sdk/activity"
	"go.temporal.io/sdk/converter"
	"go.temporal.io/sdk/testsuite"

	"google.golang.org/adk/v2/model"

	"go.temporal.io/googleadk"

	multiagent "github.com/temporalio/samples-go/googleadk/multiagent"
)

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

// TestMultiAgentWorkflow drives the coordinator/specialist tree through scripted
// FakeModels — no live LLM. The coordinator emits a transfer_to_agent call to the
// weather specialist; the specialist then calls get_weather and answers. The test
// asserts the specialist's answer surfaced and that the get_weather tool ran (as a
// real activity), proving the transfer took effect.
func TestMultiAgentWorkflow(t *testing.T) {
	var s testsuite.WorkflowTestSuite
	env := s.NewTestWorkflowEnvironment()

	env.RegisterWorkflow(multiagent.MultiAgentWorkflow)
	env.RegisterActivityWithOptions(multiagent.GetWeather, activity.RegisterOptions{Name: multiagent.WeatherToolName})

	// Track whether the get_weather activity ran — it only does if the coordinator
	// successfully transferred to the weather specialist and the specialist called
	// the tool.
	var weatherRan bool
	env.SetOnActivityStartedListener(func(info *activity.Info, _ context.Context, _ converter.EncodedValues) {
		if info.ActivityType.Name == multiagent.WeatherToolName {
			weatherRan = true
		}
	})

	// One model scripts the turns in the order the agents call it.
	//   coordinator: turn 1 delegates to the weather specialist.
	//   weather specialist: turn 1 calls get_weather, turn 2 answers.
	//   jokes specialist: never invoked in this scenario.
	fm := &recordingModel{FakeModel: googleadk.NewFakeModel(
		googleadk.FunctionCallResponse("t1", "transfer_to_agent", map[string]any{"agent_name": "weather"}),
		googleadk.FunctionCallResponse("call-1", multiagent.WeatherToolName, map[string]any{"city": "San Francisco"}),
		googleadk.TextResponse("It's sunny, 72°F in San Francisco."),
	)}
	acts, err := googleadk.NewActivities(googleadk.Config{
		Models: map[string]googleadk.ModelFactory{
			multiagent.ModelName: func(context.Context, string) (model.LLM, error) { return fm, nil },
		},
	})
	require.NoError(t, err)
	env.RegisterActivityWithOptions(acts.InvokeModel, activity.RegisterOptions{Name: googleadk.InvokeModelActivityName})

	env.ExecuteWorkflow(multiagent.MultiAgentWorkflow, "What's the weather in San Francisco?")

	require.True(t, env.IsWorkflowCompleted())
	require.NoError(t, env.GetWorkflowError())

	var answer string
	require.NoError(t, env.GetWorkflowResult(&answer))
	// The final answer came from the weather specialist after the transfer.
	assert.Contains(t, answer, "sunny")
	assert.True(t, weatherRan, "the transfer must reach the weather specialist so get_weather runs")
	fm.mu.Lock()
	defer fm.mu.Unlock()
	require.Len(t, fm.requests, 3)
	instructions := func(req *model.LLMRequest) string {
		require.NotNil(t, req.Config)
		require.NotNil(t, req.Config.SystemInstruction)
		var text string
		for _, part := range req.Config.SystemInstruction.Parts {
			text += part.Text
		}
		return text
	}
	assert.Contains(t, instructions(fm.requests[0]), "You are a router.")
	assert.Contains(t, instructions(fm.requests[1]), "You are a weather specialist.")
	assert.Contains(t, instructions(fm.requests[2]), "You are a weather specialist.")
}
