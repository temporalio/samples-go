package pauseonfailure

import (
	"testing"

	"github.com/stretchr/testify/suite"
	"go.temporal.io/sdk/testsuite"
)

type UnitTestSuite struct {
	suite.Suite
	testsuite.WorkflowTestSuite
}

func TestUnitTestSuite(t *testing.T) {
	suite.Run(t, new(UnitTestSuite))
}

func (s *UnitTestSuite) Test_BackupSucceeds() {
	env := s.NewTestWorkflowEnvironment()
	env.RegisterActivity(UploadBackup)

	env.ExecuteWorkflow(BackupWorkflow, "backups")

	s.True(env.IsWorkflowCompleted())
	s.NoError(env.GetWorkflowError())
}

func (s *UnitTestSuite) Test_BackupFailsForMissingBucket() {
	env := s.NewTestWorkflowEnvironment()
	env.RegisterActivity(UploadBackup)

	env.ExecuteWorkflow(BackupWorkflow, "missing-bucket")

	s.True(env.IsWorkflowCompleted())
	s.ErrorContains(env.GetWorkflowError(), "bucket not found")
}
