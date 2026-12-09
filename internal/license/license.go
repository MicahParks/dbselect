package license

import (
	"context"
	"crypto/ed25519"
	_ "embed"
	"encoding/base64"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"time"

	"google.golang.org/protobuf/proto"
	"google.golang.org/protobuf/types/known/timestamppb"

	licensev1 "github.com/MicahParks/dbselect/gen/dbselect/license/v1"
	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
)

const keyPrefix = "DBSELECT-1."

// trialDays is how many calendar days the Free Trial covers: PolyForm Free Trial 1.0.0 allows fewer than 32.
const trialDays = 31

var (
	ErrInvalid    = errors.New("the license key is not valid")
	ErrKeyHeld    = errors.New("dbSelect runs under a license key, which a free license does not replace")
	ErrRevoked    = errors.New("the license key was revoked")
	ErrTrialEnded = errors.New("the Free Trial has ended")
)

// revokedList is the IDs of the license keys this build refuses, one per line: refunded, disputed, or unpaid. The
// site keeps the list, and it is copied here before each release.
//
//go:embed revoked.txt
var revokedList string

// The linker sets these: publicKey names the key that licenses are signed with, released the time of the commit
// the build was made from (RFC 3339), and version the build's semver, desktop/package.json's. A build without
// released is covered by every key.
var (
	publicKey string
	released  string
	version   string
)

// Version is this build's version, empty in a build that carries none.
func Version() string {
	return version
}

// ReleaseTime is when this build's commit was made, zero in a build that carries none.
func ReleaseTime() (time.Time, error) {
	if released == "" {
		return time.Time{}, nil
	}
	t, err := time.Parse(time.RFC3339, released)
	if err != nil {
		return time.Time{}, fmt.Errorf("parse the release time this build carries: %w", err)
	}
	return t, nil
}

func Verify(key ed25519.PublicKey, licenseKey string) (*licensev1.License, error) {
	parts := strings.Split(strings.TrimSpace(licenseKey), ".")
	if len(key) != ed25519.PublicKeySize || len(parts) != 3 || parts[0]+"." != keyPrefix {
		return nil, ErrInvalid
	}
	payload, err := base64.RawURLEncoding.DecodeString(parts[1])
	if err != nil {
		return nil, ErrInvalid
	}
	signature, err := base64.RawURLEncoding.DecodeString(parts[2])
	if err != nil {
		return nil, ErrInvalid
	}
	if !ed25519.Verify(key, append([]byte(keyPrefix), payload...), signature) {
		return nil, ErrInvalid
	}
	l := &licensev1.License{}
	if err := proto.Unmarshal(payload, l); err != nil || !l.HasUpdateEndTime() {
		return nil, ErrInvalid
	}
	return l, nil
}

// Store holds what the app runs under: the license of the config file's key, else its free license.
type Store struct {
	publicKey ed25519.PublicKey
	revoked   map[string]bool
	released  time.Time
	now       func() time.Time

	mu      sync.Mutex
	license *licensev1.License
	// keyRevoked is that held.Key verifies and this build lists it as revoked.
	keyRevoked bool
	held       config.License
}

// Open starts on the config file's license. A key that does not verify is a warning, and the free license holds.
func Open(ctx context.Context, l *slog.Logger, held config.License) (*Store, error) {
	key, err := base64.StdEncoding.DecodeString(publicKey)
	if err != nil {
		return nil, fmt.Errorf("decode the license public key this build carries: %w", err)
	}
	releasedAt, err := ReleaseTime()
	if err != nil {
		return nil, err
	}
	return open(ctx, l, held, key, revokedIDs(revokedList), releasedAt, time.Now), nil
}

func open(ctx context.Context, l *slog.Logger, held config.License, key ed25519.PublicKey, revoked map[string]bool, released time.Time, now func() time.Time) *Store {
	s := &Store{publicKey: key, revoked: revoked, released: released, now: now, held: held}
	if held.Key == "" {
		return s
	}
	license, err := Verify(key, held.Key)
	switch {
	case err != nil:
		l.WarnContext(ctx, "the config file's license key is not valid: it is ignored")
	case revoked[license.GetId()]:
		s.keyRevoked = true
		l.WarnContext(ctx, "the config file's license key was revoked: enter another key or choose a free license in dbSelect",
			"id", license.GetId(),
		)
	default:
		s.license = license
	}
	return s
}

// revokedIDs reads a list of revoked license IDs, one per line.
func revokedIDs(list string) map[string]bool {
	ids := map[string]bool{}
	for line := range strings.Lines(list) {
		if id := strings.TrimSpace(line); id != "" {
			ids[id] = true
		}
	}
	return ids
}

// Verify checks a key against the public key this build carries and the license keys it lists as revoked.
func (s *Store) Verify(licenseKey string) (*licensev1.License, error) {
	license, err := Verify(s.publicKey, licenseKey)
	if err != nil {
		return nil, err
	}
	if s.revoked[license.GetId()] {
		return nil, ErrRevoked
	}
	return license, nil
}

// Key is the license key held, empty under a free license: a support message carries it, so support can reply to
// its buyer.
func (s *Store) Key() string {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.license == nil {
		return ""
	}
	return s.held.Key
}

func (s *Store) Status() *dbselectv1.LicenseStatus {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.status()
}

func (s *Store) status() *dbselectv1.LicenseStatus {
	b := dbselectv1.LicenseStatus_builder{}
	if version != "" {
		b.Version = proto.String(version)
	}
	if !s.released.IsZero() {
		b.ReleaseTime = timestamppb.New(s.released)
	}
	trialEnd := s.trialEnd()
	if !trialEnd.IsZero() {
		b.TrialStartTime = timestamppb.New(s.held.TrialStart.Time())
		b.TrialEndTime = timestamppb.New(trialEnd)
	}
	b.State = s.state().Enum()
	b.License = s.license
	return b.Build()
}

func (s *Store) state() dbselectv1.LicenseState {
	switch {
	case s.license != nil && s.covers(s.license):
		return dbselectv1.LicenseState_LICENSE_STATE_KEY
	case s.license != nil:
		return dbselectv1.LicenseState_LICENSE_STATE_UPDATES_ENDED
	case s.held.Free == config.Noncommercial:
		return dbselectv1.LicenseState_LICENSE_STATE_NONCOMMERCIAL
	case s.held.Free == config.FreeTrial && s.now().Before(s.trialEnd()):
		return dbselectv1.LicenseState_LICENSE_STATE_FREE_TRIAL
	case s.held.Free == config.FreeTrial:
		return dbselectv1.LicenseState_LICENSE_STATE_FREE_TRIAL_ENDED
	case s.keyRevoked:
		return dbselectv1.LicenseState_LICENSE_STATE_REVOKED
	}
	return dbselectv1.LicenseState_LICENSE_STATE_UNCHOSEN
}

// covers reports that a license covers this build: the day the build was released is before the day its updates end.
func (s *Store) covers(license *licensev1.License) bool {
	return s.released.IsZero() || releasedBefore(s.released, license)
}

// Covers reports that the license held covers a release made at released: every license does but a key whose
// updates end on or before that UTC day.
func (s *Store) Covers(released time.Time) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.license == nil || releasedBefore(released, s.license)
}

// releasedBefore reports that released's UTC day is before the day license's updates end.
func releasedBefore(released time.Time, license *licensev1.License) bool {
	return config.DayOf(released).Time().Before(config.DayOf(license.GetUpdateEndTime().AsTime()).Time())
}

// trialEnd is 00:00 UTC on the first day the Free Trial no longer covers, or zero before it has been chosen.
func (s *Store) trialEnd() time.Time {
	if s.held.TrialStart.IsZero() {
		return time.Time{}
	}
	return s.held.TrialStart.Time().AddDate(0, 0, trialDays)
}

// Activate verifies a key, has save write it to the config file, and holds its license. A key that save cannot
// write is not held. The key replaces the free license.
func (s *Store) Activate(licenseKey string, save func(licenseKey string) error) (*dbselectv1.LicenseStatus, error) {
	licenseKey = strings.TrimSpace(licenseKey)
	license, err := s.Verify(licenseKey)
	if err != nil {
		return nil, err
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err := save(licenseKey); err != nil {
		return nil, err
	}
	s.license = license
	s.keyRevoked = false
	s.held.Key = licenseKey
	s.held.Free = ""
	return s.status(), nil
}

// Choose has save write the config file's license with a free license chosen, the Free Trial's first day the
// first time it is chosen, and the file's key dropped, one that is revoked or does not verify, then holds it. The
// Free Trial is not chosen again once its days are over, and no free license replaces a license key.
func (s *Store) Choose(free config.FreeLicense, save func(held config.License) error) (*dbselectv1.LicenseStatus, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.license != nil {
		return nil, ErrKeyHeld
	}
	trialStart := s.held.TrialStart
	if free == config.FreeTrial {
		trialEnd := s.trialEnd()
		if trialEnd.IsZero() {
			trialStart = config.DayOf(s.now())
		} else if !s.now().Before(trialEnd) {
			return nil, fmt.Errorf("%w: it covered %s to %s", ErrTrialEnded, trialStart, config.DayOf(trialEnd.AddDate(0, 0, -1)))
		}
	}
	held := s.held
	held.Free = free
	held.TrialStart = trialStart
	held.Key = ""
	if err := save(held); err != nil {
		return nil, err
	}
	s.held = held
	s.keyRevoked = false
	return s.status(), nil
}
