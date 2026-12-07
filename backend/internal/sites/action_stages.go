package sites

import (
	"context"

	"github.com/ebash/barn/backend/internal/db"
)

// actionStage is one reported step of a synchronous site or bot action.
// run returns nil when the step finished, including delete warnings that were logged.
type actionStage struct {
	name string
	run  func(ctx context.Context) error
}

// runActionStages reports each stage from ctx. A failing stage is not finished,
// and later stages are not started. A nil reporter reports nothing and does not panic.
func runActionStages(ctx context.Context, stages []actionStage) error {
	for _, stage := range stages {
		BeginStage(ctx, stage.name)
		if err := stage.run(ctx); err != nil {
			FailStage(ctx, stage.name, err)
			return err
		}
		FinishStage(ctx, stage.name)
	}
	return nil
}

// containerStageNames returns the reported stages for start, stop, and restart.
func containerStageNames(action string) []string {
	switch action {
	case "start":
		return []string{StageStarting, StageChecking}
	case "stop":
		return []string{StageStopping, StageChecking}
	case "restart":
		return []string{StageStopping, StageStarting, StageChecking}
	default:
		return nil
	}
}

// deleteStageNames returns the reported stages for deleting a site or bot.
// removing_certificate is included only for a website with a primary host.
func deleteStageNames(site db.Site) []string {
	if IsTelegramBot(site.SiteType) {
		return []string{StageStopping, StageDeleting}
	}
	names := []string{StageStopping, StageRemovingProxy}
	if extractHost(site.PrimaryUrl) != "" {
		names = append(names, StageRemovingCertificate)
	}
	names = append(names, StageDeleting)
	return names
}
