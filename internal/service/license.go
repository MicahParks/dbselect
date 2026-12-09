package service

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"connectrpc.com/connect/v2"

	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/gen/dbselect/v1/dbselectv1connect"
	"github.com/MicahParks/dbselect/internal/config"
	"github.com/MicahParks/dbselect/internal/license"
)

type LicenseService struct {
	licenses *license.Store
	store    *config.Store
	l        *slog.Logger
}

var _ dbselectv1connect.LicenseServiceHandler = (*LicenseService)(nil)

func NewLicense(licenses *license.Store, store *config.Store, l *slog.Logger) *LicenseService {
	return &LicenseService{licenses: licenses, store: store, l: l}
}

func (s *LicenseService) GetLicense(_ context.Context, _ *dbselectv1.GetLicenseRequest) (*dbselectv1.GetLicenseResponse, error) {
	return dbselectv1.GetLicenseResponse_builder{Status: s.licenses.Status()}.Build(), nil
}

func (s *LicenseService) ActivateLicense(ctx context.Context, req *dbselectv1.ActivateLicenseRequest) (*dbselectv1.ActivateLicenseResponse, error) {
	status, err := s.licenses.Activate(req.GetKey(), func(key string) error {
		_, err := s.store.Update(func(c *config.Config) error {
			saveLicenseKey(c, key)
			return nil
		})
		return err
	})
	if errors.Is(err, license.ErrInvalid) {
		return nil, connect.NewError(connect.CodeInvalidArgument, "that license key is not valid")
	}
	if errors.Is(err, license.ErrRevoked) {
		return nil, connect.NewError(connect.CodeInvalidArgument, "that license key was revoked")
	}
	if err != nil {
		return nil, s.saveError(ctx, "the key is valid, but the server could not save it to ", err)
	}
	activated := status.GetLicense()
	s.l.InfoContext(ctx, "license activated",
		"licensee", activated.GetLicensee(),
		"kind", activated.GetKind().String(),
		"seats", activated.GetSeats(),
		"updateEnd", activated.GetUpdateEndTime().AsTime().Format(time.DateOnly),
	)
	return dbselectv1.ActivateLicenseResponse_builder{Status: status}.Build(), nil
}

func (s *LicenseService) ChooseFreeLicense(ctx context.Context, req *dbselectv1.ChooseFreeLicenseRequest) (*dbselectv1.ChooseFreeLicenseResponse, error) {
	var free config.FreeLicense
	switch req.GetLicense() {
	case dbselectv1.FreeLicense_FREE_LICENSE_NONCOMMERCIAL:
		free = config.Noncommercial
	case dbselectv1.FreeLicense_FREE_LICENSE_FREE_TRIAL:
		free = config.FreeTrial
	default:
		return nil, connect.NewError(connect.CodeInvalidArgument, "license must be Noncommercial or Free Trial")
	}
	status, err := s.licenses.Choose(free, func(held config.License) error {
		_, err := s.store.Update(func(c *config.Config) error {
			c.License = held
			return nil
		})
		return err
	})
	if errors.Is(err, license.ErrKeyHeld) || errors.Is(err, license.ErrTrialEnded) {
		return nil, connect.NewError(connect.CodeFailedPrecondition, err.Error())
	}
	if err != nil {
		return nil, s.saveError(ctx, "the server could not save the license to ", err)
	}
	s.l.InfoContext(ctx, "free license chosen",
		"license", string(free),
	)
	return dbselectv1.ChooseFreeLicenseResponse_builder{Status: status}.Build(), nil
}

// saveError answers a license the config file could not take, naming the file after message.
func (s *LicenseService) saveError(ctx context.Context, message string, err error) error {
	s.l.ErrorContext(ctx, "the license could not be saved",
		"path", s.store.Path(),
		"error", err,
	)
	return connect.NewError(connect.CodeFailedPrecondition, message+s.store.Path())
}

// saveLicenseKey puts a license key in the config: it replaces the free license, and the Free Trial's start stays.
func saveLicenseKey(c *config.Config, key string) {
	c.License.Key = key
	c.License.Free = ""
}
