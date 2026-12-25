package room

import "vibesync/internal/logs"

// MediaPermissions is the single host-controlled four-mode room media policy (SRS v2.7).
// Changing this policy never modifies playback synchronization or restarts active media workers.
// Note: this governs VibeSync endpoints and UI only; it is not DRM for already-authorized raw files.
type MediaPermissions string

const (
	MediaDisableBoth   MediaPermissions = "disable-both"
	MediaAudioOnly     MediaPermissions = "audio-only"
	MediaSubtitlesOnly MediaPermissions = "subtitles-only" // default for every new room
	MediaEnableBoth    MediaPermissions = "enable-both"
)

func (m MediaPermissions) Valid() bool {
	switch m {
	case MediaDisableBoth, MediaAudioOnly, MediaSubtitlesOnly, MediaEnableBoth:
		return true
	}
	return false
}

func (m MediaPermissions) AllowAudio() bool {
	return m == MediaAudioOnly || m == MediaEnableBoth
}

func (m MediaPermissions) AllowSubtitles() bool {
	return m == MediaSubtitlesOnly || m == MediaEnableBoth
}

func (s *Store) effectiveMediaMode() MediaPermissions {
	if s.mediaMode.Valid() {
		return s.mediaMode
	}
	return MediaSubtitlesOnly
}

func (s *Store) setMediaModeLocked(mode MediaPermissions) error {
	if !mode.Valid() {
		return ErrAction
	}
	if s.effectiveMediaMode() == mode {
		return nil
	}
	s.mediaMode = mode
	s.event(logs.PermissionChanged, "Media permissions", "")
	s.notify()
	return nil
}

// ApplyMediaPermissions updates the room's Media Permissions mode.
// Only the authenticated, admitted host may invoke this action.
func (sub *Subscription) ApplyMediaPermissions(mode MediaPermissions) error {
	s, p := sub.store, sub.person
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub.closed || p.status != "admitted" || !p.Host {
		return ErrDenied
	}
	return s.setMediaModeLocked(mode)
}
