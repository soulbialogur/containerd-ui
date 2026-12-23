package ui

import (
	"containerd-ui/i18n"
	"fmt"
	"sync"
	"testing"
)

func TestFinishOperationWithStatusKeepsErrorDetailsOutOfStatus(t *testing.T) {
	manager := NewOperationManager()
	const errorDetails = "build command failed\nverbose command output"

	manager.StartOperation("build", OpBuild)
	manager.FinishOperationWithStatus("build", false, errorDetails, i18n.T("build_phase.error"))

	operation := manager.GetOperation("build")
	if operation == nil {
		t.Fatal("GetOperation() returned nil")
	}
	if operation.Status != i18n.T("build_phase.error") {
		t.Errorf("Status = %q, want %q", operation.Status, i18n.T("build_phase.error"))
	}
	if operation.Error == nil || operation.Error.Error() != errorDetails {
		t.Errorf("Error = %v, want original details %q", operation.Error, errorDetails)
	}
}

func TestStartOperationRejectsDuplicateActiveOperation(t *testing.T) {
	manager := NewOperationManager()

	if id, started := manager.StartOperation("build", OpBuild); id != "build" || !started {
		t.Fatalf("first StartOperation() = %q, want build", id)
	}
	if id, started := manager.StartOperation("build", OpBuild); id != "build" || started {
		t.Fatalf("duplicate StartOperation() = (%q, %t), want (build, false)", id, started)
	}
	if operation := manager.GetOperation("build"); operation == nil || operation.Finished {
		t.Fatal("duplicate start should leave the original operation active")
	}

	manager.FinishOperation("build", true, "")
	if id, started := manager.StartOperation("build", OpBuild); id != "build" || !started {
		t.Fatalf("StartOperation() after finish = %q, want build", id)
	}
}

func TestStartOperationSupportsEmptyOperationID(t *testing.T) {
	manager := NewOperationManager()

	if id, started := manager.StartOperation("", OpStop); id != "" || !started {
		t.Fatalf("first StartOperation() = (%q, %t), want (empty, true)", id, started)
	}
	if id, started := manager.StartOperation("", OpStop); id != "" || started {
		t.Fatalf("duplicate StartOperation() = (%q, %t), want (empty, false)", id, started)
	}
}

func TestStartOperationAllowsOnlyOneConcurrentStart(t *testing.T) {
	manager := NewOperationManager()
	const attempts = 20
	var workers sync.WaitGroup
	var startedCount int
	var countMu sync.Mutex

	workers.Add(attempts)
	for range attempts {
		go func() {
			defer workers.Done()
			if _, started := manager.StartOperation("build", OpBuild); started {
				countMu.Lock()
				startedCount++
				countMu.Unlock()
			}
		}()
	}
	workers.Wait()

	if startedCount != 1 {
		t.Fatalf("successful starts = %d, want 1", startedCount)
	}
}

func TestProgressBarHidesFailedBuildOutsideDialog(t *testing.T) {
	progressBar := NewProgressBarComponent()
	progressBar.Show("build", OpBuild)

	progressBar.Update(&OperationProgress{
		Type:     OpBuild,
		Status:   i18n.T("build_phase.error"),
		Error:    fmt.Errorf("build command failed"),
		Finished: true,
	})

	if progressBar.label.Visible() || progressBar.bar.Visible() || progressBar.closeBtn.Visible() {
		t.Fatal("failed build should not be displayed outside its error dialog")
	}
}

func TestProgressBarKeepsOtherOperationErrorsVisible(t *testing.T) {
	progressBar := NewProgressBarComponent()
	progressBar.Show("start", OpStart)

	progressBar.Update(&OperationProgress{
		Type:     OpStart,
		Status:   i18n.T("op.error", "start failed"),
		Error:    fmt.Errorf("start failed"),
		Finished: true,
	})

	if !progressBar.label.Visible() || !progressBar.closeBtn.Visible() {
		t.Fatal("errors from non-build operations should remain visible")
	}
}
