package license

import (
	"bytes"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"log/slog"
	"maps"
	"regexp"
	"slices"
	"strings"
	"testing"
	"time"

	licensev1 "github.com/MicahParks/dbselect/gen/dbselect/license/v1"
	dbselectv1 "github.com/MicahParks/dbselect/gen/dbselect/v1"
	"github.com/MicahParks/dbselect/internal/config"
)

// Signed with the site's development seed, whose public half is the justfile's license_public_key. organizationKey
// and individualKey have updates that end in 2100, so they cover every build; endedKey's ended on 2026-01-01;
// noEndKey has no end.
const (
	devPublicKey    = "bDPzMWkauMlPLD4rhxptGTi5DSiu7NML3aWfpbJtX8Y="
	organizationKey = "DBSELECT-1.CiQwMWExZDFlYi1jNDVhLTczODktYTE2Zi0yMmVjYTkyOTdiZjIQAhoIQWNtZSBJbmMgCioGCICD1NcGMgYIgK6ZpA8.v_GdPm7LSRHVbfRddWlq6erWEUJu1cbGVRTZ7dP6etpX-lLNeYrpOXdnR20wlwmtOgtU38SFDGgCCgP217YfCA"
	individualKey   = "DBSELECT-1.CiQwMWExZDFlYi1jNDVhLTczODktYTE2Zi0yMmVjYTkyOTdiZjMQARoMQWRhIExvdmVsYWNlIAEqBgiAg9TXBjIGCICumaQP.gdtnuiOXtQsai_WjumMBYWvfrz-Bl_jUmALvtQ6ponATk3FkF0JOpg9mD-HHm4j47wKCTx-sg_rBkgKiegW2Dw"
	endedKey        = "DBSELECT-1.CiQwMWExZDFlYi1jNDVhLTczODktYTE2Zi0yMmVjYTkyOTdiZjQQARoMR3JhY2UgSG9wcGVyIAEqBgiAi9K7BjIGCIDy1soG.yJHZpb2o4asfrbXmB6kuhGHhHFY0abHn9y7bIwME9vF-U4-caLV_wxKo-gsVqRPiK8ARNEmdtZyENrrkkyJTDw"
	noEndKey        = "DBSELECT-1.CiQwMWExZDFlYi1jNDVhLTczODktYTE2Zi0yMmVjYTkyOTdiZjUQARoLQWxhbiBUdXJpbmcgASoGCICL0rsG.e26dvArq9ZLMIaVMZy33M6ssv8x4KjgxUJJwJ20I68d8sugQVrqzmXrixRqtdYyJ__QFoCJ_5JaynnlT5kvtBw"
)

// revokedID is individualKey's, which the store tests' builds list as revoked.
const revokedID = "01a1d1eb-c45a-7389-a16f-22eca9297bf3"

const revokedWarning = `the config file's license key was revoked: enter another key or choose a free license in dbSelect" id=` + revokedID

func devKey(t *testing.T) ed25519.PublicKey {
	t.Helper()
	key, err := base64.StdEncoding.DecodeString(devPublicKey)
	if err != nil {
		t.Fatal(err)
	}
	return key
}

func changedAt(key string, i int) string {
	replacement := "A"
	if key[i] == 'A' {
		replacement = "B"
	}
	return key[:i] + replacement + key[i+1:]
}

func at(s string) time.Time {
	t, err := time.Parse(time.RFC3339, s)
	if err != nil {
		panic(err)
	}
	return t
}

func day(s string) config.Day {
	return config.DayOf(at(s + "T00:00:00Z"))
}

func TestVerify(t *testing.T) {
	otherKey, _, err := ed25519.GenerateKey(nil)
	if err != nil {
		t.Fatal(err)
	}
	signatureStart := strings.LastIndex(organizationKey, ".") + 1
	tests := map[string]struct {
		publicKey    ed25519.PublicKey
		key          string
		wantLicensee string
		wantKind     licensev1.Kind
		wantSeats    int32
		wantErr      bool
	}{
		"an organization license": {
			publicKey:    devKey(t),
			key:          organizationKey,
			wantLicensee: "Acme Inc",
			wantKind:     licensev1.Kind_KIND_ORGANIZATION,
			wantSeats:    10,
		},
		"an individual license": {
			publicKey:    devKey(t),
			key:          individualKey,
			wantLicensee: "Ada Lovelace",
			wantKind:     licensev1.Kind_KIND_INDIVIDUAL,
			wantSeats:    1,
		},
		"space around the key": {
			publicKey:    devKey(t),
			key:          "  " + organizationKey + "\n",
			wantLicensee: "Acme Inc",
			wantKind:     licensev1.Kind_KIND_ORGANIZATION,
			wantSeats:    10,
		},
		"no update end":         {publicKey: devKey(t), key: noEndKey, wantErr: true},
		"a changed payload":     {publicKey: devKey(t), key: changedAt(organizationKey, len(keyPrefix)), wantErr: true},
		"a changed signature":   {publicKey: devKey(t), key: changedAt(organizationKey, signatureStart), wantErr: true},
		"another version":       {publicKey: devKey(t), key: "DBSELECT-2." + organizationKey[len(keyPrefix):], wantErr: true},
		"no signature":          {publicKey: devKey(t), key: organizationKey[:signatureStart-1], wantErr: true},
		"not a key":             {publicKey: devKey(t), key: "hunter2", wantErr: true},
		"empty":                 {publicKey: devKey(t), key: "", wantErr: true},
		"another signer's key":  {publicKey: otherKey, key: organizationKey, wantErr: true},
		"a build with no key":   {publicKey: nil, key: organizationKey, wantErr: true},
		"a truncated build key": {publicKey: devKey(t)[:16], key: organizationKey, wantErr: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			got, err := Verify(tt.publicKey, tt.key)
			if tt.wantErr {
				if !errors.Is(err, ErrInvalid) {
					t.Fatalf("err = %v, want ErrInvalid", err)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if got.GetLicensee() != tt.wantLicensee || got.GetKind() != tt.wantKind || got.GetSeats() != tt.wantSeats {
				t.Errorf("got %v", got)
			}
			if !got.GetUpdateEndTime().AsTime().Equal(at("2100-01-01T00:00:00Z")) {
				t.Errorf("update end = %v", got.GetUpdateEndTime().AsTime())
			}
		})
	}
}

func openStore(t *testing.T, held config.License, released, now string) (*Store, *bytes.Buffer) {
	t.Helper()
	var log bytes.Buffer
	var releasedAt time.Time
	if released != "" {
		releasedAt = at(released)
	}
	clock := func() time.Time { return at(now) }
	revoked := map[string]bool{revokedID: true}
	return open(t.Context(), slog.New(slog.NewTextHandler(&log, nil)), held, devKey(t), revoked, releasedAt, clock), &log
}

func TestRevokedIDs(t *testing.T) {
	tests := map[string]struct {
		list string
		want []string
	}{
		"none":                          {list: "", want: []string{}},
		"one per line, with blank ones": {list: "a\n\n  b \r\nc", want: []string{"a", "b", "c"}},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			if got := slices.Sorted(maps.Keys(revokedIDs(tt.list))); !slices.Equal(got, tt.want) {
				t.Errorf("got %q, want %q", got, tt.want)
			}
		})
	}
}

// TestRevokedList holds the list this build carries to license IDs, which are UUIDv7s: a line that is not one
// revokes nothing.
func TestRevokedList(t *testing.T) {
	uuidV7 := regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-7[0-9a-f]{3}-[89ab][0-9a-f]{3}-[0-9a-f]{12}$`)
	for id := range revokedIDs(revokedList) {
		if !uuidV7.MatchString(id) {
			t.Errorf("revoked.txt: %q is not a license ID", id)
		}
	}
}

func TestStatus(t *testing.T) {
	trial := config.License{Free: config.FreeTrial, TrialStart: day("2026-11-19")}
	tests := map[string]struct {
		held        config.License
		released    string
		now         string
		want        dbselectv1.LicenseState
		wantWarning string
	}{
		"nothing chosen": {
			now:  "2026-11-19T12:00:00Z",
			want: dbselectv1.LicenseState_LICENSE_STATE_UNCHOSEN,
		},
		"Noncommercial": {
			held: config.License{Free: config.Noncommercial},
			now:  "2026-11-19T12:00:00Z",
			want: dbselectv1.LicenseState_LICENSE_STATE_NONCOMMERCIAL,
		},
		"the Free Trial's first day": {
			held: trial,
			now:  "2026-11-19T00:00:00Z",
			want: dbselectv1.LicenseState_LICENSE_STATE_FREE_TRIAL,
		},
		"the Free Trial's 31st day": {
			held: trial,
			now:  "2026-12-19T23:59:59Z",
			want: dbselectv1.LicenseState_LICENSE_STATE_FREE_TRIAL,
		},
		"the Free Trial's 32nd day": {
			held: trial,
			now:  "2026-12-20T00:00:00Z",
			want: dbselectv1.LicenseState_LICENSE_STATE_FREE_TRIAL_ENDED,
		},
		"Noncommercial after the Free Trial": {
			held: config.License{Free: config.Noncommercial, TrialStart: day("2026-01-01")},
			now:  "2026-11-19T12:00:00Z",
			want: dbselectv1.LicenseState_LICENSE_STATE_NONCOMMERCIAL,
		},
		"a key that covers the build": {
			held:     config.License{Key: organizationKey},
			released: "2026-11-19T10:00:00-05:00",
			now:      "2026-11-19T12:00:00Z",
			want:     dbselectv1.LicenseState_LICENSE_STATE_KEY,
		},
		"a key over a free license": {
			held:     config.License{Key: organizationKey, Free: config.Noncommercial},
			released: "2026-11-19T10:00:00Z",
			now:      "2026-11-19T12:00:00Z",
			want:     dbselectv1.LicenseState_LICENSE_STATE_KEY,
		},
		"a build released the day before the key's updates end": {
			held:     config.License{Key: endedKey},
			released: "2025-12-31T23:59:59Z",
			now:      "2026-11-19T12:00:00Z",
			want:     dbselectv1.LicenseState_LICENSE_STATE_KEY,
		},
		"a build released the day the key's updates end": {
			held:     config.License{Key: endedKey},
			released: "2025-12-31T19:00:00-05:00",
			now:      "2026-11-19T12:00:00Z",
			want:     dbselectv1.LicenseState_LICENSE_STATE_UPDATES_ENDED,
		},
		"a build with no release time": {
			held: config.License{Key: endedKey},
			now:  "2026-11-19T12:00:00Z",
			want: dbselectv1.LicenseState_LICENSE_STATE_KEY,
		},
		"a key that is not one": {
			held:        config.License{Key: "hunter2", Free: config.Noncommercial},
			now:         "2026-11-19T12:00:00Z",
			want:        dbselectv1.LicenseState_LICENSE_STATE_NONCOMMERCIAL,
			wantWarning: "the config file's license key is not valid: it is ignored",
		},
		"a revoked key": {
			held:        config.License{Key: individualKey},
			now:         "2026-11-19T12:00:00Z",
			want:        dbselectv1.LicenseState_LICENSE_STATE_REVOKED,
			wantWarning: revokedWarning,
		},
		"a revoked key under a free license": {
			held:        config.License{Key: individualKey, Free: config.FreeTrial, TrialStart: day("2026-11-19")},
			now:         "2026-11-19T12:00:00Z",
			want:        dbselectv1.LicenseState_LICENSE_STATE_FREE_TRIAL,
			wantWarning: revokedWarning,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			store, log := openStore(t, tt.held, tt.released, tt.now)
			status := store.Status()
			if status.GetState() != tt.want {
				t.Errorf("state = %v, want %v", status.GetState(), tt.want)
			}
			if tt.wantWarning == "" && strings.Contains(log.String(), "level=WARN") || !strings.Contains(log.String(), tt.wantWarning) {
				t.Errorf("log = %s, want the warning %q", log, tt.wantWarning)
			}
			if status.HasReleaseTime() != (tt.released != "") {
				t.Errorf("release time = %v", status.GetReleaseTime())
			}
			if status.HasLicense() != (status.GetState() == dbselectv1.LicenseState_LICENSE_STATE_KEY || status.GetState() == dbselectv1.LicenseState_LICENSE_STATE_UPDATES_ENDED) {
				t.Errorf("license = %v", status.GetLicense())
			}
		})
	}
}

func TestStoreCovers(t *testing.T) {
	tests := map[string]struct {
		held     config.License
		released string
		want     bool
	}{
		"nothing chosen":                       {released: "2099-01-01T00:00:00Z", want: true},
		"Noncommercial":                        {held: config.License{Free: config.Noncommercial}, released: "2099-01-01T00:00:00Z", want: true},
		"the Free Trial":                       {held: config.License{Free: config.FreeTrial, TrialStart: day("2026-11-19")}, released: "2099-01-01T00:00:00Z", want: true},
		"a key, the day before its update end": {held: config.License{Key: endedKey}, released: "2025-12-31T23:59:59Z", want: true},
		"a key, on its update end":             {held: config.License{Key: endedKey}, released: "2026-01-01T00:00:00Z"},
		"a key, after its update end":          {held: config.License{Key: endedKey}, released: "2026-02-01T00:00:00Z"},
		"a key's update end in UTC":            {held: config.License{Key: endedKey}, released: "2025-12-31T20:00:00-05:00"},
		"a key that covers years":              {held: config.License{Key: organizationKey}, released: "2099-12-31T00:00:00Z", want: true},
		"a revoked key, as no key":             {held: config.License{Key: individualKey}, released: "2101-01-01T00:00:00Z", want: true},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			s, _ := openStore(t, tt.held, "2025-06-01T00:00:00Z", "2026-11-19T12:00:00Z")
			if got := s.Covers(at(tt.released)); got != tt.want {
				t.Fatalf("Covers = %v, want %v", got, tt.want)
			}
		})
	}
}

func TestStatusTrialDays(t *testing.T) {
	store, _ := openStore(t, config.License{Free: config.FreeTrial, TrialStart: day("2026-11-19")}, "", "2026-11-19T12:00:00Z")
	status := store.Status()
	if got := status.GetTrialStartTime().AsTime(); !got.Equal(at("2026-11-19T00:00:00Z")) {
		t.Errorf("start = %v", got)
	}
	if got := status.GetTrialEndTime().AsTime(); !got.Equal(at("2026-12-20T00:00:00Z")) {
		t.Errorf("end = %v, want the 32nd day", got)
	}
}

func TestStoreActivate(t *testing.T) {
	store, _ := openStore(t, config.License{Free: config.Noncommercial}, "2026-11-19T10:00:00Z", "2026-11-19T12:00:00Z")
	var saved []string
	save := func(key string) error {
		saved = append(saved, key)
		return nil
	}

	for key, want := range map[string]error{"DBSELECT-1.bm90.YSBrZXk": ErrInvalid, noEndKey: ErrInvalid, individualKey: ErrRevoked} {
		if _, err := store.Activate(key, save); !errors.Is(err, want) {
			t.Fatalf("err = %v, want %v", err, want)
		}
	}
	if len(saved) != 0 {
		t.Fatalf("an invalid key was saved: %q", saved)
	}

	unwritable := errors.New("read-only file system")
	if _, err := store.Activate(organizationKey, func(string) error { return unwritable }); !errors.Is(err, unwritable) {
		t.Fatalf("err = %v, want the save's error", err)
	}
	if got := store.Status().GetState(); got != dbselectv1.LicenseState_LICENSE_STATE_NONCOMMERCIAL {
		t.Fatalf("a key that was not saved is held: %v", got)
	}

	status, err := store.Activate(" "+endedKey+"\n", save)
	if err != nil {
		t.Fatal(err)
	}
	if status.GetState() != dbselectv1.LicenseState_LICENSE_STATE_UPDATES_ENDED || status.GetLicense().GetLicensee() != "Grace Hopper" {
		t.Errorf("activated %v", status)
	}
	if len(saved) != 1 || saved[0] != endedKey {
		t.Errorf("saved %q, want the key without the space around it", saved)
	}

	if status, err = store.Activate(organizationKey, save); err != nil {
		t.Fatal(err)
	}
	if status.GetState() != dbselectv1.LicenseState_LICENSE_STATE_KEY || status.GetLicense().GetLicensee() != "Acme Inc" {
		t.Errorf("a second key left %v", status)
	}
	if store.held.Free != "" {
		t.Errorf("free = %q after a key, want none", store.held.Free)
	}
}

func TestStoreChoose(t *testing.T) {
	tests := map[string]struct {
		held      config.License
		now       string
		choose    config.FreeLicense
		wantErr   error
		wantSaved config.License
		wantState dbselectv1.LicenseState
	}{
		"Noncommercial": {
			now:       "2026-11-19T12:00:00Z",
			choose:    config.Noncommercial,
			wantSaved: config.License{Free: config.Noncommercial},
			wantState: dbselectv1.LicenseState_LICENSE_STATE_NONCOMMERCIAL,
		},
		"the Free Trial, first chosen": {
			held:      config.License{Free: config.Noncommercial},
			now:       "2026-11-19T23:00:00-05:00",
			choose:    config.FreeTrial,
			wantSaved: config.License{Free: config.FreeTrial, TrialStart: day("2026-11-20")},
			wantState: dbselectv1.LicenseState_LICENSE_STATE_FREE_TRIAL,
		},
		"the Free Trial, chosen again within its days": {
			held:      config.License{Free: config.Noncommercial, TrialStart: day("2026-11-19")},
			now:       "2026-12-19T12:00:00Z",
			choose:    config.FreeTrial,
			wantSaved: config.License{Free: config.FreeTrial, TrialStart: day("2026-11-19")},
			wantState: dbselectv1.LicenseState_LICENSE_STATE_FREE_TRIAL,
		},
		"Noncommercial after the Free Trial keeps its start": {
			held:      config.License{Free: config.FreeTrial, TrialStart: day("2026-01-01")},
			now:       "2026-11-19T12:00:00Z",
			choose:    config.Noncommercial,
			wantSaved: config.License{Free: config.Noncommercial, TrialStart: day("2026-01-01")},
			wantState: dbselectv1.LicenseState_LICENSE_STATE_NONCOMMERCIAL,
		},
		"a free license over a revoked key drops it": {
			held:      config.License{Key: individualKey, TrialStart: day("2026-01-01")},
			now:       "2026-11-19T12:00:00Z",
			choose:    config.Noncommercial,
			wantSaved: config.License{Free: config.Noncommercial, TrialStart: day("2026-01-01")},
			wantState: dbselectv1.LicenseState_LICENSE_STATE_NONCOMMERCIAL,
		},
		"a free license over a key that is not valid drops it": {
			held:      config.License{Key: "hunter2"},
			now:       "2026-11-19T12:00:00Z",
			choose:    config.Noncommercial,
			wantSaved: config.License{Free: config.Noncommercial},
			wantState: dbselectv1.LicenseState_LICENSE_STATE_NONCOMMERCIAL,
		},
		"the Free Trial after its days": {
			held:    config.License{Free: config.FreeTrial, TrialStart: day("2026-11-19")},
			now:     "2026-12-20T00:00:00Z",
			choose:  config.FreeTrial,
			wantErr: ErrTrialEnded,
		},
		"a free license over a key": {
			held:    config.License{Key: organizationKey},
			now:     "2026-11-19T12:00:00Z",
			choose:  config.Noncommercial,
			wantErr: ErrKeyHeld,
		},
	}
	for name, tt := range tests {
		t.Run(name, func(t *testing.T) {
			store, _ := openStore(t, tt.held, "", tt.now)
			var got []config.License
			status, err := store.Choose(tt.choose, func(held config.License) error {
				got = append(got, held)
				return nil
			})
			if tt.wantErr != nil {
				if !errors.Is(err, tt.wantErr) {
					t.Fatalf("err = %v, want %v", err, tt.wantErr)
				}
				if len(got) != 0 {
					t.Errorf("saved %v", got)
				}
				return
			}
			if err != nil {
				t.Fatal(err)
			}
			if len(got) != 1 || got[0] != tt.wantSaved {
				t.Errorf("saved %v, want %v", got, tt.wantSaved)
			}
			if status.GetState() != tt.wantState || store.Status().GetState() != tt.wantState {
				t.Errorf("state = %v, want %v", status.GetState(), tt.wantState)
			}
		})
	}
}

func TestStoreChooseUnsaved(t *testing.T) {
	store, _ := openStore(t, config.License{}, "", "2026-11-19T12:00:00Z")
	unwritable := errors.New("read-only file system")
	_, err := store.Choose(config.FreeTrial, func(config.License) error { return unwritable })
	if !errors.Is(err, unwritable) {
		t.Fatalf("err = %v, want the save's error", err)
	}
	if status := store.Status(); status.GetState() != dbselectv1.LicenseState_LICENSE_STATE_UNCHOSEN || status.HasTrialStartTime() {
		t.Errorf("a choice that was not saved is held: %v", status)
	}
}
