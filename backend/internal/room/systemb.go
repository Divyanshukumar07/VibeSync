package room

import (
	"time"
	"vibesync/internal/helper"
	"vibesync/internal/logs"
)

func (s *Store) ensureSystemBLocked() *helper.SystemBManager {
	if s.systemB == nil {
		s.systemB = helper.NewSystemBManager()
	}
	return s.systemB
}

// SystemBStatus returns the full host-only concurrent System A + System B view (FR-179).
func (s *Store) SystemBStatus(ownerToken string) (helper.ConcurrentHelperView, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if !s.isOwner(ownerToken) {
		return helper.ConcurrentHelperView{}, ErrDenied
	}
	return s.ensureSystemBLocked().Snapshot(s.systemAEnabled, ""), nil
}

// ProposeSystemB proposes an explicit consent-based System B task to an admitted participant (FR-171).
func (sub *Subscription) ProposeSystemB(targetID string, scopes []helper.ServiceScope, commitment helper.SystemBCommitment) (helper.SystemBTask, error) {
	s, p := sub.store, sub.person
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub.closed || p.status != "admitted" || !p.Host || !s.isOwner(p.token) {
		return helper.SystemBTask{}, ErrDenied
	}
	var target *participant
	for _, other := range s.people {
		if other.ID == targetID && other.status == "admitted" && !other.Host && other.connections > 0 {
			target = other
			break
		}
	}
	if target == nil {
		return helper.SystemBTask{}, ErrRequest
	}
	tk, err := s.ensureSystemBLocked().ProposeTask(true, target.ID, target.Name, scopes, commitment, time.Now())
	if err != nil {
		return helper.SystemBTask{}, err
	}
	s.event(logs.PermissionChanged, "System B task proposed", target.ID)
	s.notify()
	return tk, nil
}

// RespondSystemB records explicit Accept or Reject derived strictly from sub.person.ID (FR-171).
func (sub *Subscription) RespondSystemB(taskID string, accept bool) (helper.SystemBTask, error) {
	s, p := sub.store, sub.person
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub.closed || p.status != "admitted" || p.Host {
		return helper.SystemBTask{}, ErrDenied
	}
	tk, err := s.ensureSystemBLocked().RespondTask(p.ID, taskID, accept, time.Now())
	if err != nil {
		return helper.SystemBTask{}, err
	}
	s.event(logs.PermissionChanged, "System B task "+string(tk.Status), p.ID)
	s.notify()
	return tk, nil
}

// WithdrawSystemB withdraws the caller's own System B task while allowing them to keep watching (FR-171, BR-030).
func (sub *Subscription) WithdrawSystemB(taskID string) (helper.SystemBTask, error) {
	s, p := sub.store, sub.person
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub.closed || p.status != "admitted" || p.Host {
		return helper.SystemBTask{}, ErrDenied
	}
	tk, err := s.ensureSystemBLocked().WithdrawTask(p.ID, taskID, "", time.Now())
	if err != nil {
		return helper.SystemBTask{}, err
	}
	s.event(logs.PermissionChanged, "System B task withdrawn", p.ID)
	s.notify()
	return tk, nil
}

// CancelSystemB cancels a task (host-only) and rebalances remaining accepted helpers.
func (sub *Subscription) CancelSystemB(taskID string) (helper.SystemBTask, error) {
	s, p := sub.store, sub.person
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub.closed || p.status != "admitted" || !p.Host || !s.isOwner(p.token) {
		return helper.SystemBTask{}, ErrDenied
	}
	tk, err := s.ensureSystemBLocked().CancelTask(true, taskID, "", time.Now())
	if err != nil {
		return helper.SystemBTask{}, err
	}
	s.event(logs.PermissionChanged, "System B task cancelled", tk.HelperID)
	s.notify()
	return tk, nil
}

// DistributeSystemB sets Equal or Custom weight distribution for one service scope (FR-172).
func (sub *Subscription) DistributeSystemB(scope helper.ServiceScope, mode helper.DistributionMode, weights map[string]float64) (helper.ScopeDistribution, error) {
	s, p := sub.store, sub.person
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub.closed || p.status != "admitted" || !p.Host || !s.isOwner(p.token) {
		return helper.ScopeDistribution{}, ErrDenied
	}
	dist, err := s.ensureSystemBLocked().SetDistribution(true, scope, mode, weights)
	if err != nil {
		return helper.ScopeDistribution{}, err
	}
	s.notify()
	return dist, nil
}

// AdjustSystemB narrows scope, lowers commitment, or updates weight (host-only; expansion triggers re-consent) (FR-173).
func (sub *Subscription) AdjustSystemB(taskID string, scopes []helper.ServiceScope, commitment *helper.SystemBCommitment, weight *float64) (helper.SystemBTask, error) {
	s, p := sub.store, sub.person
	s.mu.Lock()
	defer s.mu.Unlock()
	if sub.closed || p.status != "admitted" || !p.Host || !s.isOwner(p.token) {
		return helper.SystemBTask{}, ErrDenied
	}
	tk, err := s.ensureSystemBLocked().AdjustTask(true, taskID, scopes, commitment, weight, time.Now())
	if err != nil {
		return helper.SystemBTask{}, err
	}
	s.notify()
	return tk, nil
}
