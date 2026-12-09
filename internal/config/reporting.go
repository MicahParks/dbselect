package config

import "errors"

// Reporting is the reporting screen's answer: whether crash reports and a day's usage counts go to the site, and
// whether the list of versions is downloaded from it. A zero Chosen is unanswered, and nothing is counted, sent, or
// downloaded.
type Reporting struct {
	CrashReports   bool `json:"crashReports"`
	UsageAnalytics bool `json:"usageAnalytics"`
	UpdateCheck    bool `json:"updateCheck"`
	// Chosen is the day the screen was answered.
	Chosen Day `json:"chosen,omitzero"`
}

func (r Reporting) Answered() bool {
	return !r.Chosen.IsZero()
}

// SendsCrashes reports that a crash report may go: the screen answered with Crash reports on.
func (r Reporting) SendsCrashes() bool {
	return r.Answered() && r.CrashReports
}

// CountsUsage reports that usage is counted and its days sent: the screen answered with Usage analytics on.
func (r Reporting) CountsUsage() bool {
	return r.Answered() && r.UsageAnalytics
}

// ChecksUpdates reports that the list of versions is downloaded once a day: the screen answered with the check on.
func (r Reporting) ChecksUpdates() bool {
	return r.Answered() && r.UpdateCheck
}

func (r Reporting) validate() error {
	if !r.Answered() && (r.CrashReports || r.UsageAnalytics || r.UpdateCheck) {
		return errors.New("reporting.chosen is required when reporting.crashReports, reporting.usageAnalytics, or reporting.updateCheck is on")
	}
	return nil
}
