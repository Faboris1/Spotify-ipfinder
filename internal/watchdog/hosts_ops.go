package watchdog

import (
	"context"
	"errors"
	"maps"
	"os"
	"path/filepath"
	"time"

	"github.com/Faboris1/Spotify-ipfinder/internal/config"
	"github.com/Faboris1/Spotify-ipfinder/internal/domains"
	"github.com/Faboris1/Spotify-ipfinder/internal/hosts"
	"github.com/Faboris1/Spotify-ipfinder/internal/i18n"
)

func (s *Service) refreshHostsStatus() {
	st, err := s.d.ReadStatus(s.d.HostsPath, s.backupDir())
	if err != nil {
		s.recordEvent(eventWarn, i18n.Tf("watchdog.event_hosts_read_err", err.Error()))
		return
	}
	s.mu.Lock()
	s.snap.ActiveIP = st.IP
	s.snap.DomainCount = len(st.Domains)
	s.snap.HasCovers = st.HasLikedCover
	if !st.Active {
		s.snap.CoverFallbackIP = ""
		s.domainIPs = nil
	} else {
		s.domainIPs = maps.Clone(st.DomainIPs)
		s.snap.CoverFallbackIP = coverFallbackFromDomainIPs(st.IP, st.DomainIPs)
	}
	s.mu.Unlock()
}

func (s *Service) removeManagedEntries(managed []string) (bool, error) {
	bdir, err := s.ensureBackupDirProtected()
	if err != nil {
		return false, err
	}
	return s.removeManagedEntriesWithDir(bdir, managed)
}

func (s *Service) removeManagedEntriesWithDir(bdir string, managed []string) (bool, error) {
	if s.d.RemoveManagedResult != nil {
		return s.d.RemoveManagedResult(s.d.HostsPath, bdir, managed)
	}
	if s.d.RemoveManaged == nil {
		return false, i18nError("watchdog.err_remove_unavailable")
	}
	return true, s.d.RemoveManaged(s.d.HostsPath, bdir, managed)
}

func (s *Service) flushDNSIfEnabled(ctx context.Context, cfg config.Config) {
	if !cfg.FlushDNSOnChange || s.d.FlushDNS == nil {
		return
	}
	if err := s.d.FlushDNS(ctx); err != nil {
		s.recordEvent(eventWarn, i18n.Tf("watchdog.event_dns_flush_err", err.Error()))
	}
}

// RemoveHosts removes managed Spotify entries from hosts and pauses the watchdog
// so it does not immediately overwrite the user's choice.
func (s *Service) RemoveHosts(ctx context.Context, allowUAC bool) error {
	if !s.scanMu.TryLock() {
		return i18nError("watchdog.msg_busy_op")
	}
	defer s.scanMu.Unlock()
	defer s.beginBusyOp()()

	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()
	managed := domains.AllManagedHosts(true)

	var (
		changed = true
		err     error
	)
	if s.d.IsAdmin() {
		changed, err = s.removeManagedEntries(managed)
		if err == nil && changed {
			s.flushDNSIfEnabled(ctx, cfg)
		}
	} else if allowUAC && s.d.ElevatedRemove != nil {
		err = s.d.ElevatedRemove(ctx, managed)
	} else {
		err = errNeedsAdmin
	}
	if err != nil {
		s.recordEvent(eventErr, i18n.Tf("watchdog.event_hosts_remove_err", err.Error()))
		s.emitUpdate()
		return err
	}
	msg := i18n.T("watchdog.msg_removed_paused")
	if !changed {
		msg = i18n.T("watchdog.msg_removed_none_paused")
	}
	s.pauseAfterHostsAction(msg)
	return nil
}

// RestoreHosts restores the original hosts backup (or removes managed entries
// when the original backup does not exist) and pauses the watchdog.
func (s *Service) RestoreHosts(ctx context.Context, allowUAC bool) error {
	if !s.scanMu.TryLock() {
		return i18nError("watchdog.msg_busy_op")
	}
	defer s.scanMu.Unlock()
	defer s.beginBusyOp()()

	s.mu.Lock()
	cfg := s.cfg
	s.mu.Unlock()

	msg := i18n.T("watchdog.msg_restored_paused")
	var err error
	if s.d.IsAdmin() {
		var changed bool
		changed, msg, err = s.restoreHostsAdmin()
		if err == nil && changed {
			s.flushDNSIfEnabled(ctx, cfg)
		}
	} else if allowUAC && s.d.ElevatedRestore != nil {
		err = s.d.ElevatedRestore(ctx)
	} else {
		err = errNeedsAdmin
	}
	if err != nil {
		s.recordEvent(eventErr, i18n.Tf("watchdog.event_hosts_restore_err", err.Error()))
		s.emitUpdate()
		return err
	}
	s.pauseAfterHostsAction(msg)
	return nil
}

func (s *Service) restoreHostsAdmin() (bool, string, error) {
	bdir, err := s.ensureBackupDirProtected()
	if err != nil {
		return false, "", err
	}
	if bdir == "" {
		return false, "", errProtectedBackupDirUnset
	}
	origPath := filepath.Join(bdir, hosts.OrigBackupName)
	info, statErr := os.Lstat(origPath)
	if statErr == nil {
		if !info.Mode().IsRegular() {
			return false, "", i18nError("watchdog.err_backup_not_regular")
		}
		if err := s.d.RestoreHosts(s.d.HostsPath, origPath); err != nil {
			return false, "", err
		}
		return true, i18n.T("watchdog.msg_restored_paused"), nil
	}
	if !errors.Is(statErr, os.ErrNotExist) {
		return false, "", statErr
	}
	changed, err := s.removeManagedEntriesWithDir(bdir, domains.AllManagedHosts(true))
	if err != nil {
		return false, "", err
	}
	if !changed {
		return false, i18n.T("watchdog.msg_restored_none_paused"), nil
	}
	return true, i18n.T("watchdog.msg_restored_removed_paused"), nil
}

func (s *Service) pauseAfterHostsAction(msg string) {
	s.refreshHostsStatus()
	s.mu.Lock()
	if s.cfg.Watchdog.Enabled {
		s.snap.ManualPaused = true
	}
	s.snap.PendingApply = nil
	s.snap.Failures = 0
	s.snap.NextCheckAt = time.Time{}
	s.snap.State = StatePaused
	s.snap.StatusText = msg
	ev := s.appendEventLocked(eventInfo, msg)
	s.mu.Unlock()
	s.dispatchEvent(ev)
	s.emitUpdate()
	s.wake()
}

// RestartSpotify delegates to the configured Spotify restart implementation.
func (s *Service) RestartSpotify(ctx context.Context) error {
	if s.d.RestartSpotify == nil {
		return i18nError("watchdog.err_restart_unavailable")
	}
	err := s.d.RestartSpotify(ctx)
	if err != nil {
		s.recordEvent(eventErr, i18n.Tf("watchdog.event_spotify_restart_err", err.Error()))
	} else {
		s.recordEvent(eventInfo, i18n.T("watchdog.event_spotify_restarted"))
	}
	s.emitUpdate()
	return err
}
