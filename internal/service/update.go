package service

import (
	"context"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/update"
)

// UpdateService is the window's side of the update check: what the list kept offers. Nothing here fetches it.
type UpdateService struct {
	updates *update.Checker
}

var _ dbselectv1connect.UpdateServiceHandler = (*UpdateService)(nil)

func NewUpdate(updates *update.Checker) *UpdateService {
	return &UpdateService{updates: updates}
}

func (s *UpdateService) GetUpdate(_ context.Context, _ *dbselectv1.GetUpdateRequest) (*dbselectv1.GetUpdateResponse, error) {
	return s.updates.Update(), nil
}
