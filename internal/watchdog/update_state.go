package watchdog

import (
	"context"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

// RecordUpdateError appends an error event for update failures and emits a snapshot update.
func (s *Service) RecordUpdateError(msg string) {
	s.recordEvent(eventErr, msg)
	s.emitUpdate()
}

// ClearLatestRelease clears any cached release tag/URL and emits an update if changed.
func (s *Service) ClearLatestRelease() {
	s.mu.Lock()
	s.updateGen++
	changed := s.snap.LatestReleaseTag != "" || s.snap.LatestReleaseURL != ""
	s.snap.LatestReleaseTag = ""
	s.snap.LatestReleaseURL = ""
	s.mu.Unlock()
	if changed {
		s.emitUpdate()
	}
}

func (s *Service) commitUpdateInfo(gen uint64, info UpdateInfo, now time.Time) (isNew bool, stale bool, ev *Event) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.updateGen != gen {
		return false, true, nil
	}
	s.snap.UpdateCheckedAt = now
	if !info.Available || info.LatestTag == "" {
		s.snap.LatestReleaseTag = ""
		s.snap.LatestReleaseURL = ""
		return false, false, nil
	}
	isNew = info.LatestTag != s.snap.LatestReleaseTag
	s.snap.LatestReleaseTag = info.LatestTag
	s.snap.LatestReleaseURL = info.ReleaseURL
	if isNew {
		e := s.appendEventLocked(eventInfo, i18n.Tf("watchdog.event_update_available", info.LatestTag))
		ev = &e
	}
	return isNew, false, ev
}

// CheckForUpdate checks for a newer release, records it in Snapshot, clears
// stale release info when no update is available, and notifies once per tag
// when notify is true and NotificationsEnabled is set.
func (s *Service) CheckForUpdate(ctx context.Context, notify bool) (UpdateInfo, error) {
	if s.d.CheckUpdate == nil {
		return UpdateInfo{}, nil
	}
	s.mu.Lock()
	s.updateGen++
	gen := s.updateGen
	s.mu.Unlock()

	info, err := s.d.CheckUpdate(ctx)
	if err != nil {
		return UpdateInfo{}, err
	}
	isNew, stale, ev := s.commitUpdateInfo(gen, info, s.d.Now())
	if stale {
		return info, nil
	}
	if ev != nil {
		s.dispatchEvent(*ev)
	}
	s.emitUpdate()
	if notify && isNew && ctx.Err() == nil {
		s.notify(i18n.T("watchdog.notify_title"), i18n.Tf("watchdog.notify_update", info.LatestTag))
	}
	return info, nil
}
