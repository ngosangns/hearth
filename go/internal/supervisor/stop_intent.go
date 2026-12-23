package supervisor

import (
	"sync"

	"github.com/ngosangns/hearth/go/internal/state"
)

// RequestStop records that a stop or restart has been accepted for serviceID
// but has not run yet. An in-flight start gives up its wait, so the accepted
// operation can take the service's queue, and no start that has not begun may
// begin. The returned func withdraws the request; call it right before the
// stop or restart runs.
func (s *ProcessSupervisor) RequestStop(serviceID string) (done func()) {
	s.tokensMu.Lock()
	s.pendingStops[serviceID]++
	s.tokens[serviceID]++
	s.tokensMu.Unlock()
	s.abortBuild(serviceID)
	var once sync.Once
	return func() {
		once.Do(func() {
			s.tokensMu.Lock()
			defer s.tokensMu.Unlock()
			if s.pendingStops[serviceID]--; s.pendingStops[serviceID] <= 0 {
				delete(s.pendingStops, serviceID)
			}
		})
	}
}

// StopRequested reports whether an accepted stop or restart is still waiting.
func (s *ProcessSupervisor) StopRequested(serviceID string) bool {
	s.tokensMu.Lock()
	defer s.tokensMu.Unlock()
	return s.pendingStops[serviceID] > 0
}

// claimStartToken is cancel for a start: it refuses when a stop is waiting,
// and the check and the new token are one step, so a RequestStop always either
// prevents the start or supersedes it.
func (s *ProcessSupervisor) claimStartToken(serviceID string) (uint64, bool) {
	s.tokensMu.Lock()
	defer s.tokensMu.Unlock()
	if s.pendingStops[serviceID] > 0 {
		return 0, false
	}
	s.tokens[serviceID]++
	return s.tokens[serviceID], true
}

// Retire refuses new starts of ids until release, for a catalog reload that is
// removing them.
func (s *ProcessSupervisor) Retire(ids []string) (release func()) {
	s.tokensMu.Lock()
	defer s.tokensMu.Unlock()
	for _, id := range ids {
		s.retired[id]++
	}
	return func() {
		s.tokensMu.Lock()
		defer s.tokensMu.Unlock()
		for _, id := range ids {
			if s.retired[id]--; s.retired[id] <= 0 {
				delete(s.retired, id)
			}
		}
	}
}

func (s *ProcessSupervisor) isRetired(serviceID string) bool {
	s.tokensMu.Lock()
	defer s.tokensMu.Unlock()
	return s.retired[serviceID] > 0
}

// StopIfActive waits for whatever holds the service's queue and then stops it
// if it is active. It reports whether it stopped something.
func (s *ProcessSupervisor) StopIfActive(serviceID string) (bool, error) {
	s.cancel(serviceID)
	s.abortBuild(serviceID)
	stopped := false
	err := s.withQueue(serviceID, func() error {
		st := s.state(serviceID)
		if st == nil || !IsActiveState(st.ActualState) {
			return nil
		}
		if err := s.stopLocked(serviceID, nil); err != nil {
			return err
		}
		stopped = true
		return nil
	})
	return stopped, err
}

// stopRefused is the exit of a stop that could not stop the process. The row
// goes back to running, never left at `stopping`, and the watch and probe that
// the stop's new token retired are armed again so a later exit is still seen.
func (s *ProcessSupervisor) stopRefused(serviceID string, before *state.ServiceLifecycleState, cause error) error {
	if before.Identity == nil || !IsActiveState(before.ActualState) {
		return cause
	}
	actual, readiness := before.ActualState, before.Readiness
	switch actual {
	case state.ActualStopping, state.ActualStarting, state.ActualPreparing, state.ActualQueuedStart:
		actual, readiness = state.ActualRunningUnready, state.ReadinessNotReady
	}
	s.active.Lock()
	delete(s.actives, serviceID)
	s.active.Unlock()
	s.transition(serviceID, before.Generation, actual, readiness, Changes{
		Identity: setv(*before.Identity), Error: setv("Stop failed: " + cause.Error()),
	})
	profile, err := profileFor(s.host.Catalog(), serviceID)
	if err != nil {
		return cause
	}
	token := s.currentToken(serviceID)
	if !s.hasLiveOutputTail(serviceID) {
		s.attachOutput(serviceID, outputSource(before.Identity, true))
	}
	s.armAdoptedWatch(serviceID, *before.Identity, profile.Command, before.Generation, token)
	s.spawnContinuousProbe(serviceID, &profile, before.Generation, cloneIdentity(before.Identity), token, true)
	return cause
}
