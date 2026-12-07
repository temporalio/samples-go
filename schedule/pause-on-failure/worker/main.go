package main

import (
	"log"

	"go.temporal.io/sdk/client"
	"go.temporal.io/sdk/contrib/envconfig"
	"go.temporal.io/sdk/worker"

	pauseonfailure "github.com/temporalio/samples-go/schedule/pause-on-failure"
)

func main() {
	// The client and worker are heavyweight objects that should be created once per process.
	c, err := client.Dial(envconfig.MustLoadDefaultClientOptions())
	if err != nil {
		log.Fatalln("Unable to create client", err)
	}
	defer c.Close()

	w := worker.New(c, pauseonfailure.TaskQueue, worker.Options{})

	w.RegisterWorkflow(pauseonfailure.BackupWorkflow)
	w.RegisterActivity(pauseonfailure.UploadBackup)

	err = w.Run(worker.InterruptCh())
	if err != nil {
		log.Fatalln("Unable to start worker", err)
	}
}
