package main

import (
	"context"
	"log"
	"time"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/contrib/envconfig"

	"go.temporal.io/googleadk"

	humanintheloop "github.com/temporalio/samples-go/googleadk/humanintheloop"
)

func main() {
	// The client is a heavyweight object that should be created once per process.
	c, err := client.Dial(envconfig.MustLoadDefaultClientOptions())
	if err != nil {
		log.Fatalln("Unable to create client", err)
	}
	defer c.Close()

	workflowOptions := client.StartWorkflowOptions{
		ID:        "google-adk-hitl_workflowID",
		TaskQueue: humanintheloop.TaskQueue,
	}

	request := "Please delete the resource named prod-db."
	we, err := c.ExecuteWorkflow(context.Background(), workflowOptions, humanintheloop.ApprovalWorkflow, request)
	if err != nil {
		log.Fatalln("Unable to execute workflow", err)
	}
	log.Println("Started workflow", "WorkflowID", we.GetID(), "RunID", we.GetRunID())

	// The agent will call delete_resource, which pauses awaiting human approval.
	// The workflow durably blocks on the confirmation signal — it would
	// stay blocked indefinitely (surviving worker restarts) until a decision
	// arrives. Here we simulate a human approving each request returned by the
	// query. A real operator should inspect the tool arguments before approving.
	var res humanintheloop.Result
	done := make(chan error, 1)
	go func() { done <- we.Get(context.Background(), &res) }()
	ticker := time.NewTicker(time.Second)
	defer ticker.Stop()
	sent := map[string]bool{}
	for {
		select {
		case err := <-done:
			if err != nil {
				log.Fatalln("Unable to get workflow result", err)
			}
			log.Printf("Approved=%v answer=%q", res.Approved, res.Answer)
			return
		case <-ticker.C:
			value, err := c.QueryWorkflow(context.Background(), we.GetID(), we.GetRunID(), humanintheloop.PendingConfirmationsQuery)
			if err != nil {
				log.Println("Unable to query pending confirmations; will retry", err)
				continue
			}
			var pending []googleadk.PendingConfirmation
			if err := value.Get(&pending); err != nil {
				log.Fatalln("Unable to decode pending confirmations", err)
			}
			for _, request := range pending {
				if sent[request.FunctionCallID] {
					continue
				}
				log.Printf("Approving %s: %s (tool call: %+v)", request.FunctionCallID, request.Hint, request.OriginalCall)
				decision := googleadk.ConfirmationDecision{FunctionCallID: request.FunctionCallID, Confirmed: true}
				if err := c.SignalWorkflow(context.Background(), we.GetID(), we.GetRunID(), googleadk.ConfirmationSignalName, decision); err != nil {
					log.Fatalln("Unable to signal approval", err)
				}
				sent[request.FunctionCallID] = true
			}
		}
	}
}
