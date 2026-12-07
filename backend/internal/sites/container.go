package sites

import (
	"context"
	"errors"
	"fmt"

	"github.com/google/uuid"
	"github.com/jackc/pgx/v5"

	"github.com/ebash/barn/backend/internal/db"
	"github.com/ebash/barn/backend/internal/docker"
)

// ContainerActionResponse is returned after start/stop/restart.
type ContainerActionResponse struct {
	Action    string                 `json:"action"`
	Container docker.ContainerStatus `json:"container"`
}

func (s *Service) StopContainer(ctx context.Context, id uuid.UUID) (ContainerActionResponse, error) {
	const action = "stop"
	names := containerStageNames(action)
	var site db.Site
	if err := runActionStages(ctx, []actionStage{{
		name: names[0],
		run: func(ctx context.Context) error {
			loaded, err := s.queries.GetSite(ctx, id)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return ErrNotFound
				}
				return fmt.Errorf("get site: %w", err)
			}
			site = loaded
			if err := s.docker.Stop(ctx, containerNamesForSite(site)...); err != nil {
				return fmt.Errorf("stop container: %w", err)
			}
			return nil
		},
	}}); err != nil {
		return ContainerActionResponse{}, err
	}

	// Status is not a stage. It is recorded after stopping and before checking.
	_, _ = s.queries.UpdateSiteStatus(ctx, db.UpdateSiteStatusParams{
		ID:     id,
		Status: "stopped",
	})

	var st docker.ContainerStatus
	if err := runActionStages(ctx, []actionStage{{
		name: names[1],
		run: func(ctx context.Context) error {
			inspected, err := inspectSiteContainer(ctx, s.docker, site)
			if err != nil {
				return err
			}
			st = inspected
			return nil
		},
	}}); err != nil {
		return ContainerActionResponse{}, err
	}
	return ContainerActionResponse{Action: action, Container: st}, nil
}

func (s *Service) StartContainer(ctx context.Context, id uuid.UUID) (ContainerActionResponse, error) {
	const action = "start"
	names := containerStageNames(action)
	var site db.Site
	if err := runActionStages(ctx, []actionStage{{
		name: names[0],
		run: func(ctx context.Context) error {
			loaded, err := s.queries.GetSite(ctx, id)
			if err != nil {
				if errors.Is(err, pgx.ErrNoRows) {
					return ErrNotFound
				}
				return fmt.Errorf("get site: %w", err)
			}
			if loaded.Status == "draft" {
				return fmt.Errorf("%w: deploy the site before starting the container", ErrInvalidInput)
			}
			env, err := s.loadContainerEnv(ctx, id)
			if err != nil {
				return err
			}
			if err := RunSiteContainer(ctx, s.docker, loaded, env); err != nil {
				return fmt.Errorf("start container: %w", err)
			}
			site = loaded
			return nil
		},
	}}); err != nil {
		return ContainerActionResponse{}, err
	}

	// Status is not a stage. It is recorded after starting and before checking.
	_, _ = s.queries.UpdateSiteStatus(ctx, db.UpdateSiteStatusParams{
		ID:     id,
		Status: "active",
	})

	var st docker.ContainerStatus
	if err := runActionStages(ctx, []actionStage{{
		name: names[1],
		run: func(ctx context.Context) error {
			inspected, err := inspectSiteContainer(ctx, s.docker, site)
			if err != nil {
				return err
			}
			st = inspected
			return nil
		},
	}}); err != nil {
		return ContainerActionResponse{}, err
	}
	return ContainerActionResponse{Action: action, Container: st}, nil
}

func (s *Service) RestartContainer(ctx context.Context, id uuid.UUID) (ContainerActionResponse, error) {
	const action = "restart"
	names := containerStageNames(action)
	var site db.Site
	if err := runActionStages(ctx, []actionStage{
		{
			name: names[0],
			run: func(ctx context.Context) error {
				loaded, err := s.queries.GetSite(ctx, id)
				if err != nil {
					if errors.Is(err, pgx.ErrNoRows) {
						return ErrNotFound
					}
					return fmt.Errorf("get site: %w", err)
				}
				if loaded.Status == "draft" {
					return fmt.Errorf("%w: deploy the site before restarting the container", ErrInvalidInput)
				}
				site = loaded
				if err := s.docker.Stop(ctx, containerNamesForSite(site)...); err != nil {
					return fmt.Errorf("stop container: %w", err)
				}
				return nil
			},
		},
		{
			name: names[1],
			run: func(ctx context.Context) error {
				env, err := s.loadContainerEnv(ctx, id)
				if err != nil {
					return err
				}
				if err := RunSiteContainer(ctx, s.docker, site, env); err != nil {
					return fmt.Errorf("start container: %w", err)
				}
				return nil
			},
		},
	}); err != nil {
		return ContainerActionResponse{}, err
	}

	// Status is not a stage. It is recorded after starting and before checking.
	_, _ = s.queries.UpdateSiteStatus(ctx, db.UpdateSiteStatusParams{
		ID:     id,
		Status: "active",
	})

	var st docker.ContainerStatus
	if err := runActionStages(ctx, []actionStage{{
		name: names[2],
		run: func(ctx context.Context) error {
			inspected, err := inspectSiteContainer(ctx, s.docker, site)
			if err != nil {
				return err
			}
			st = inspected
			return nil
		},
	}}); err != nil {
		return ContainerActionResponse{}, err
	}
	return ContainerActionResponse{Action: action, Container: st}, nil
}
