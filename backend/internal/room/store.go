// Package room owns admission, identity and presence. Transports only see
// per-session views, never the set of credentials.
package room

import (
	"crypto/rand"
	"crypto/subtle"
	"encoding/base64"
	"errors"
	"slices"
	"strings"
	"sync"
	"time"
	"unicode"
	"unicode/utf8"
	"vibesync/internal/compat"
	"vibesync/internal/helper"
	"vibesync/internal/logs"
)

const alphabet = "ABCDEFGHJKLMNPQRSTUVWXYZ23456789"
const grace = 60 * time.Second

var (
	ErrName    = errors.New("Use a name of 1–32 characters without control characters.")
	ErrBusy    = errors.New("A room is already running on this host.")
	ErrCode    = errors.New("Room not found. Check the code and host address.")
	ErrLocked  = errors.New("This room is locked by the host. New joins are currently disabled.")
	ErrDenied  = errors.New("Session unavailable.")
	ErrRequest = errors.New("This request is no longer waiting.")
	ErrAction  = errors.New("Invalid host action.")
)

type Member struct {
	Device         *Device `json:"device,omitempty"`
	ID             string  `json:"id"`
	Name           string  `json:"name"`
	Host           bool    `json:"host"`
	Online         bool    `json:"online"`
	HelperEligible bool    `json:"helperEligible,omitempty"`
	HelperActive   bool    `json:"helperActive,omitempty"`
}

type View struct {
	Notifications    []Notification   `json:"notifications,omitempty"`
	Playback         *Playback        `json:"playback,omitempty"`
	Control          *Control         `json:"control,omitempty"`
	Chat             *ChatState       `json:"chat,omitempty"`
	Voice            *VoiceState      `json:"voice,omitempty"`
	Camera           *CameraState     `json:"camera,omitempty"`
	MediaPermissions MediaPermissions             `json:"mediaPermissions,omitempty"`
	SystemAEnabled   bool                         `json:"systemAEnabled,omitempty"`
	SystemB          *helper.ConcurrentHelperView `json:"systemB,omitempty"`
	Movie            *Movie                       `json:"movie,omitempty"`
	Status           string           `json:"status"`
	Self             string           `json:"self,omitempty"`
	Members          []Member         `json:"members,omitempty"`
	// Host-only fields.
	Code     string   `json:"code,omitempty"`
	Approval bool     `json:"approval,omitempty"`
	Locked   bool     `json:"locked,omitempty"`
	Waiting  []Member `json:"waiting,omitempty"`
}

type Command struct {
	MovieID  string           `json:"movieId,omitempty"`
	Action   string           `json:"action"`
	ID       string           `json:"id"`
	Approval *bool            `json:"approval"`
	Locked   *bool            `json:"locked,omitempty"`
	Enabled  *bool            `json:"enabled,omitempty"`
	Mode     MediaPermissions `json:"mode,omitempty"`
}

type participant struct {
	everConnected   bool
	control         *bool
	chatSend        *bool
	chatReceive     *bool
	chatAllowedFrom uint64
	chatTimes       []time.Time
	micSend         *bool
	micReceive      *bool
	micActive       bool
	voiceTimes      []time.Time
	camSend         *bool
	camReceive      *bool
	camActive       bool
	camTimes        []time.Time
	lastPlayErrAt   time.Time
	Member
	token       string
	status      string
	connections int
	expiry      *time.Timer
	expiresAt   time.Time
}

// Store hosts one temporary room per server. A closed changed channel wakes
// every observer. Slow observers can skip intermediate states without blocking
// mutations or building unbounded message queues.
type Store struct {
	Logger          *logs.Logger
	Compat          *compat.Engine
	events          []Notification
	eventID         uint64
	chat            []ChatMessage
	chatID          uint64
	chatRelayActive int
	chatDisabled    bool
	micDisabled     bool
	camDisabled     bool
	mediaMode       MediaPermissions
	systemAEnabled  bool
	helperEpoch     uint64
	helperSigner    *helper.TokenSigner
	helperRegistry  *helper.HelperRegistry
	helperSessions  *helper.HelperSessionManager
	systemB         *helper.SystemBManager
	subs            []*Subscription
	playback        Playback
	controlEveryone bool
	movie           *movieFile
	mu              sync.Mutex
	code            string
	approval        bool
	locked          bool
	people          []*participant
	changed         chan struct{}
}

// MatchesCode supplies discovery with a yes/no answer, never room membership.
func (s *Store) MatchesCode(code string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.code != "" && s.code == strings.ToUpper(strings.TrimSpace(code))
}

// IsAdmittedMember reports whether token belongs to an active admitted participant (host or guest).
// Pending, rejected, expired, and cross-room tokens always return false.
func (s *Store) IsAdmittedMember(token string) bool {
	if token == "" {
		return false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.people {
		if p.status == "admitted" && EqualSecret(p.token, token) {
			return true
		}
	}
	return false
}

func secret() string {
	var b [32]byte
	rand.Read(b[:])
	return base64.RawURLEncoding.EncodeToString(b[:])
}

func newCode() string {
	var b [8]byte
	rand.Read(b[:])
	for i, n := range b {
		b[i] = alphabet[n&31] // Exactly 32 symbols, five uniform bits each.
	}
	return string(b[:])
}

func newPerson(name string, host bool) (*participant, error) {
	name = strings.TrimSpace(name)
	if name == "" || utf8.RuneCountInString(name) > 32 || strings.IndexFunc(name, func(r rune) bool {
		return unicode.IsControl(r) || unicode.In(r, unicode.Cf, unicode.Zl, unicode.Zp)
	}) >= 0 {
		return nil, ErrName
	}
	return &participant{Member: Member{ID: secret()[:16], Name: name, Host: host}, token: secret(), status: "admitted"}, nil
}

func (s *Store) notify() {
	if s.changed != nil {
		close(s.changed)
	}
	s.changed = make(chan struct{})
}

func (s *Store) Create(name string, approval bool) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.code != "" {
		return "", ErrBusy
	}
	p, err := newPerson(name, true)
	if err != nil {
		return "", err
	}
	signer, err := helper.NewTokenSigner()
	if err != nil {
		return "", err
	}
	s.code, s.approval, s.mediaMode, s.systemAEnabled, s.people = newCode(), approval, MediaSubtitlesOnly, false, []*participant{p}
	s.helperEpoch++
	s.helperSigner = signer
	s.helperRegistry = helper.NewHelperRegistry()
	s.helperSessions = helper.NewHelperSessionManager()
	s.systemB = helper.NewSystemBManager()
	s.Record(logs.RoomCreated)
	s.notify()
	return p.token, nil
}

func (s *Store) Join(code, name string) (string, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.code == "" || strings.ToUpper(strings.TrimSpace(code)) != s.code {
		return "", ErrCode
	}
	if s.locked {
		return "", ErrLocked
	}
	p, err := newPerson(name, false)
	if err != nil {
		return "", err
	}
	if s.approval {
		p.status = "pending"
	}
	s.people = append(s.people, p)
	if p.status == "pending" {
		s.event(logs.JoinRequested, p.Name, "host")
	} else {
		s.event(logs.JoinAccepted, p.Name, "")
	}
	s.expireLater(p)
	s.notify()
	return p.token, nil
}

// VerifyMemberToken validates an admitted member token without granting host authority.
func (s *Store) VerifyMemberToken(token string) (id, name string, isHost, ok bool) {
	if token == "" {
		return "", "", false, false
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.people {
		if p.status == "admitted" && EqualSecret(p.token, token) {
			return p.ID, p.Name, p.Host, true
		}
	}
	return "", "", false, false
}

func (s *Store) onlineAdmittedIDsLocked(excludeID string) map[string]bool {
	out := make(map[string]bool, len(s.people))
	for _, p := range s.people {
		if p.ID != excludeID && p.status == "admitted" && p.Online {
			out[p.ID] = true
		}
	}
	return out
}

func (s *Store) remove(p *participant, status string) {
	audience := ""
	if p.status == "pending" {
		audience = "host"
	}
	if status == "rejected" {
		s.event(logs.JoinRejected, p.Name, "host")
	} else {
		s.event(logs.Departure, p.Name, audience)
	}
	if p.expiry != nil {
		p.expiry.Stop()
	}
	if s.helperRegistry != nil {
		s.helperRegistry.Remove(p.ID)
	}
	if s.helperSessions != nil {
		if w := s.helperSessions.Detach(p.ID); w != nil {
			go func() { _ = w.Close() }()
		}
	}
	if s.systemB != nil {
		reason := "Participant disconnected or left; assignment unavailable (no unconsenting PC recruited)."
		if status == "kicked" {
			reason = "Participant removed by host; attempted redistribution across already-accepting helpers."
		}
		s.systemB.RedistributeOnDisconnect(p.ID, s.onlineAdmittedIDsLocked(p.ID), nil, reason, time.Now())
	}
	p.status = status
	i := slices.Index(s.people, p)
	s.people = slices.Delete(s.people, i, i+1)
	s.notify()
}

// An unused join credential also expires if its first socket never arrives.
func (s *Store) expireLater(p *participant) {
	p.expiresAt = time.Now().Add(grace)
	var timer *time.Timer
	timer = time.AfterFunc(grace, func() {
		s.mu.Lock()
		defer s.mu.Unlock()
		if p.expiry == timer && p.connections == 0 && slices.Contains(s.people, p) {
			s.remove(p, "ended")
		}
	})
	p.expiry = timer
}

// EqualSecret compares opaque credentials in constant time when lengths match.
// Empty secrets never match.
func EqualSecret(a, b string) bool {
	if len(a) == 0 || len(a) != len(b) {
		return false
	}
	return subtle.ConstantTimeCompare([]byte(a), []byte(b)) == 1
}

func (s *Store) isOwner(token string) bool {
	return len(s.people) > 0 && EqualSecret(s.people[0].token, token)
}

func (s *Store) IsOwner(token string) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.isOwner(token)
}

func (s *Store) Admin(token string, c Command) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isOwner(token) {
		return ErrDenied
	}
	switch c.Action {
	case "stop-movie":
		// A delayed confirmation must never stop a replacement movie.
		if s.movie == nil || c.ID != s.movie.ID {
			return ErrAction
		}
		old := s.movie
		s.movie = nil
		s.playback = Playback{Revision: s.playback.Revision + 1}
		s.ensureHelperRegistryLocked().HandleMovieTransition("stop-movie", "")
		s.notify()
		// Close FFmpeg & caches outside s.mu so chat/voice/snapshots never stall.
		s.mu.Unlock()
		if old.compat != nil {
			old.compat.Close()
		}
		if old.subs != nil {
			old.subs.Close()
		}
		old.file.Close()
		s.mu.Lock()
		return nil
	case "end":
		s.Record(logs.RoomEnded)
		s.events = nil
		s.eventID = 0
		s.chat = nil
		s.chatID = 0
		s.chatDisabled = false
		s.micDisabled = false
		s.camDisabled = false
		s.mediaMode = MediaSubtitlesOnly
		s.systemAEnabled = false
		s.helperSigner = nil
		s.helperEpoch++
		if s.helperRegistry != nil {
			s.helperRegistry.HandleMovieTransition("room-shutdown", "")
		}
		oldSessions := s.helperSessions
		s.helperSessions = nil
		if s.systemB != nil {
			s.systemB.Clear()
		}
		s.subs = nil
		s.playback = Playback{}
		s.controlEveryone = false
		old := s.movie
		s.movie = nil
		for _, p := range s.people {
			if p.expiry != nil {
				p.expiry.Stop()
			}
			p.status = "ended"
		}
		s.code, s.people, s.approval, s.locked = "", nil, false, false
		s.notify()
		// Close FFmpeg, helper workers & caches outside s.mu so departing guests receive room-ended immediately.
		s.mu.Unlock()
		if oldSessions != nil {
			oldSessions.Clear()
		}
		if old != nil {
			if old.compat != nil {
				old.compat.Close()
			}
			if old.subs != nil {
				old.subs.Close()
			}
			old.file.Close()
		}
		s.mu.Lock()
		return nil
	case "policy":
		if c.Approval == nil {
			return ErrAction
		}
		// A policy change applies to future joins only.
		s.approval = *c.Approval
		s.event(logs.PermissionChanged, "Join approval", "host")
	case "lock":
		if c.Locked == nil {
			return ErrAction
		}
		// Locking blocks new joins while keeping existing admitted members and active movie intact.
		s.locked = *c.Locked
		s.event(logs.PermissionChanged, "Room lock", "host")
	case "kick":
		for _, p := range s.people {
			if p.ID == c.ID && !p.Host && p.status == "admitted" {
				p.micActive = false
				p.camActive = false
				s.remove(p, "kicked")
				return nil
			}
		}
		return ErrRequest
	case "media-mode":
		return s.setMediaModeLocked(c.Mode)
	case "system-a":
		if c.Enabled == nil {
			return ErrAction
		}
		s.setSystemAEnabledLocked(*c.Enabled)
		return nil
	case "default-audio":
		return s.setDefaultAudioLocked(c.MovieID, c.ID)
	case "accept", "reject":
		for _, p := range s.people {
			if p.ID == c.ID && p.status == "pending" {
				if c.Action == "reject" {
					s.remove(p, "rejected")
				} else {
					p.status = "admitted"
					s.event(logs.JoinAccepted, p.Name, "")
					s.notify()
				}
				return nil
			}
		}
		return ErrRequest
	default:
		return ErrAction
	}
	s.notify()
	return nil
}

// CloseForShutdown ends the active room and notifies guests immediately before
// releasing FFmpeg/movie handles outside the room lock.
func (s *Store) CloseForShutdown() {
	s.mu.Lock()
	if s.code == "" && s.movie == nil && len(s.people) == 0 {
		s.mu.Unlock()
		return
	}
	s.Record(logs.RoomEnded)
	s.events = nil
	s.eventID = 0
	s.chat = nil
	s.chatID = 0
	s.chatDisabled = false
	s.micDisabled = false
	s.camDisabled = false
	s.systemAEnabled = false
	s.helperSigner = nil
	s.helperEpoch++
	if s.helperRegistry != nil {
		s.helperRegistry.HandleMovieTransition("room-shutdown", "")
	}
	s.subs = nil
	s.playback = Playback{}
	s.controlEveryone = false
	old := s.movie
	s.movie = nil
	for _, p := range s.people {
		if p.expiry != nil {
			p.expiry.Stop()
		}
		p.status = "ended"
	}
	s.code, s.people, s.approval, s.locked = "", nil, false, false
	s.notify()
	s.mu.Unlock()
	if old != nil {
		if old.compat != nil {
			old.compat.Close()
		}
		if old.subs != nil {
			old.subs.Close()
		}
		old.file.Close()
	}
}

func (s *Store) Leave(token string) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.people {
		if !p.Host && EqualSecret(p.token, token) {
			s.remove(p, "ended")
			return nil
		}
	}
	return ErrDenied
}

type Subscription struct {
	closed          bool // protected by store.mu
	chatInitialized bool // protected by store.mu
	chatCursor      uint64
	voiceSignals    chan VoiceSignal
	cameraSignals   chan CameraSignal
	store           *Store
	person          *participant
	once            sync.Once
}

// IsHost reports whether this active subscription belongs to the admitted room host.
func (sub *Subscription) IsHost() bool {
	s, p := sub.store, sub.person
	s.mu.Lock()
	defer s.mu.Unlock()
	return !sub.closed && p.status == "admitted" && p.Host
}

func (s *Store) Subscribe(token string, host bool, devices ...Device) (*Subscription, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	for _, p := range s.people {
		if p.Host == host && EqualSecret(p.token, token) {
			// Enforce the deadline even if a busy scheduler delays the timer.
			if !p.Host && p.connections == 0 && !time.Now().Before(p.expiresAt) {
				s.remove(p, "ended")
				return nil, ErrDenied
			}
			if p.expiry != nil {
				p.expiry.Stop()
				p.expiry = nil
			}
			p.connections++
			if len(devices) > 0 {
				device := devices[0]
				p.Device = &device
				s.notify()
			}
			if !p.Online {
				if p.everConnected {
					audience := ""
					if p.status == "pending" {
						audience = "host"
					}
					s.event(logs.Reconnect, p.Name, audience)
				}
				p.everConnected = true
				p.Online = true
				s.notify()
			}
			sub := &Subscription{store: s, person: p, voiceSignals: make(chan VoiceSignal, voiceSignalBuffer), cameraSignals: make(chan CameraSignal, cameraSignalBuffer)}
			s.subs = append(s.subs, sub)
			return sub, nil
		}
	}
	return nil, ErrDenied
}

func (sub *Subscription) Close() {
	sub.once.Do(func() {
		s, p := sub.store, sub.person
		var discSessions *helper.HelperSessionManager
		var discID string
		s.mu.Lock()
		p.connections--
		sub.closed = true
		if idx := slices.Index(s.subs, sub); idx >= 0 {
			s.subs = slices.Delete(s.subs, idx, idx+1)
		}
		if p.connections == 0 && slices.Contains(s.people, p) {
			p.Online = false
			p.micActive = false
			p.camActive = false
			if s.helperSessions != nil {
				discSessions = s.helperSessions
				discID = p.ID
			}
			if s.systemB != nil {
				s.systemB.RedistributeOnDisconnect(p.ID, s.onlineAdmittedIDsLocked(p.ID), nil, "Helper disconnected; attempted redistribution across already-accepting helpers.", time.Now())
			}
			audience := ""
			if p.status == "pending" {
				audience = "host"
			}
			s.event(logs.Disconnect, p.Name, audience)
			if !p.Host {
				s.expireLater(p)
			}
			s.notify()
		}
		s.mu.Unlock()
		if discSessions != nil {
			discSessions.Disconnect(discID)
		}
	})
}

// Snapshot and its wake-up channel are captured under the same lock so an
// admission decision cannot fall between reading and subscribing.
func (sub *Subscription) Snapshot() (View, <-chan struct{}) {
	s, p := sub.store, sub.person
	s.mu.Lock()
	defer s.mu.Unlock()
	v := View{Status: p.status}
	if p.status != "admitted" {
		return v, s.changed
	}
	v.Self = p.ID
	for _, event := range s.events {
		if event.audience == "" || p.Host || event.audience == p.ID {
			v.Notifications = append(v.Notifications, event)
		}
	}
	v.Control = &Control{Toggle: true, Allowed: s.canControl(p), Everyone: s.controlEveryone}
	v.Chat = &ChatState{Enabled: !s.chatDisabled, CanSend: s.canChatSend(p), CanReceive: s.canChatReceive(p)}
	v.Voice = &VoiceState{Enabled: !s.micDisabled, CanSend: s.canMicSend(p), CanReceive: s.canMicReceive(p)}
	v.Camera = &CameraState{Enabled: !s.camDisabled, CanSend: s.canCamSend(p), CanReceive: s.canCamReceive(p)}
	v.MediaPermissions = s.effectiveMediaMode()
	v.SystemAEnabled = s.systemAEnabled
	if s.systemB != nil {
		forMember := p.ID
		if p.Host {
			forMember = ""
		}
		var workersActive bool
		var liveMap map[string]bool
		if s.helperSessions != nil {
			workersActive = s.helperSessions.SystemAWorkersActive()
			liveMap = s.helperSessions.LiveSystemBWorkerMap()
		}
		sb := s.systemB.SnapshotWithRuntime(s.systemAEnabled, s.systemAEnabled && workersActive, liveMap, forMember)
		if len(sb.SystemBTasks) > 0 || len(sb.Services) > 0 {
			v.SystemB = &sb
		}
	}
	for _, other := range s.people {
		if other.status == "admitted" && other.Online && other.micActive && s.canMicSend(other) {
			v.Voice.Active = append(v.Voice.Active, other.ID)
		}
		if other.status == "admitted" && other.Online && other.camActive && s.canCamSend(other) {
			v.Camera.Active = append(v.Camera.Active, other.ID)
		}
	}
	if p.Host {
		v.Control.Overrides = make(map[string]bool)
		v.Chat.Overrides = make(map[string]bool)
		v.Chat.ReceiveBlocked = make(map[string]bool)
		v.Voice.Overrides = make(map[string]bool)
		v.Voice.ReceiveBlocked = make(map[string]bool)
		v.Camera.Overrides = make(map[string]bool)
		v.Camera.ReceiveBlocked = make(map[string]bool)
		for _, other := range s.people {
			if other.control != nil {
				v.Control.Overrides[other.ID] = *other.control
			}
			if other.chatSend != nil {
				v.Chat.Overrides[other.ID] = *other.chatSend
			}
			if other.chatReceive != nil && !*other.chatReceive {
				v.Chat.ReceiveBlocked[other.ID] = true
			}
			if other.micSend != nil {
				v.Voice.Overrides[other.ID] = *other.micSend
			}
			if other.micReceive != nil && !*other.micReceive {
				v.Voice.ReceiveBlocked[other.ID] = true
			}
			if other.camSend != nil {
				v.Camera.Overrides[other.ID] = *other.camSend
			}
			if other.camReceive != nil && !*other.camReceive {
				v.Camera.ReceiveBlocked[other.ID] = true
			}
		}
	}
	if s.movie != nil {
		playback := s.playback
		v.Playback = &playback
		m := s.movie.Movie
		if s.movie.compat != nil && m.Compat != nil {
			cp := *m.Compat
			genID, off, ws, we, st := s.movie.compat.ActiveWindow()
			cp.Generation, cp.Offset = genID, off
			cp.WindowStart, cp.WindowEnd, cp.State = ws, we, string(st)
			m.Compat = &cp
		}
		v.Movie = &m
	}
	if p.Host {
		v.Code, v.Approval, v.Locked = s.code, s.approval, s.locked
	}
	var helperMap map[string]helper.HelperSessionSnapshot
	if p.Host && s.helperSessions != nil {
		snaps := s.helperSessions.Snapshot()
		if len(snaps) > 0 {
			helperMap = make(map[string]helper.HelperSessionSnapshot, len(snaps))
			for _, sn := range snaps {
				helperMap[sn.HelperID] = sn
			}
		}
	}
	for _, other := range s.people {
		if other.status == "admitted" {
			member := other.Member
			if !p.Host {
				member.Device = nil
			} else if sn, ok := helperMap[other.ID]; ok && other.Online {
				member.HelperEligible = sn.Eligible && sn.Consented
				member.HelperActive = sn.WorkerAttached
			}
			v.Members = append(v.Members, member)
		} else if p.Host {
			v.Waiting = append(v.Waiting, other.Member)
		}
	}
	return v, s.changed
}

// ActiveState reports whether a room is open and whether a movie is loaded without mutating state.
func (s *Store) ActiveState() (activeRoom, activeMovie bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.code != "", s.movie != nil
}
