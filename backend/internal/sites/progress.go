package sites

import "context"

// StagePhase is one moment in a synchronous site or bot action.
type StagePhase string

const (
	StageStart StagePhase = "start"
	StageDone  StagePhase = "done"
	StageError StagePhase = "error"
)

const (
	StageStarting            = "starting"
	StageChecking            = "checking"
	StageStopping            = "stopping"
	StageRemovingProxy       = "removing_proxy"
	StageRemovingCertificate = "removing_certificate"
	StageDeleting            = "deleting"
	StageExporting           = "exporting"
	StageSaving              = "saving"
	StageCreating            = "creating"
)

// StageEvent is emitted when a synchronous action stage starts, finishes, or fails.
// Phase "error" ends the action: later stages must not be reported as done.
type StageEvent struct {
	Stage string     `json:"stage"`
	Phase StagePhase `json:"phase"`
	Error string     `json:"error,omitempty"`
}

// StageReporter receives stage events. A nil reporter reports nothing.
type StageReporter func(StageEvent)

type stageReporterKey struct{}

// WithStageReporter attaches an optional reporter.
// MCP and ordinary JSON handlers leave it unset and keep the previous results.
func WithStageReporter(ctx context.Context, reporter StageReporter) context.Context {
	if reporter == nil {
		return ctx
	}
	return context.WithValue(ctx, stageReporterKey{}, reporter)
}

// ReportStage emits event when ctx carries a reporter.
func ReportStage(ctx context.Context, event StageEvent) {
	reporter, _ := ctx.Value(stageReporterKey{}).(StageReporter)
	if reporter == nil {
		return
	}
	reporter(event)
}

// BeginStage reports that stage has started.
func BeginStage(ctx context.Context, stage string) {
	ReportStage(ctx, StageEvent{Stage: stage, Phase: StageStart})
}

// FinishStage reports that stage completed successfully.
func FinishStage(ctx context.Context, stage string) {
	ReportStage(ctx, StageEvent{Stage: stage, Phase: StageDone})
}

// FailStage reports that stage failed. The caller must not finish later stages.
func FailStage(ctx context.Context, stage string, err error) {
	message := ""
	if err != nil {
		message = err.Error()
	}
	ReportStage(ctx, StageEvent{Stage: stage, Phase: StageError, Error: message})
}
