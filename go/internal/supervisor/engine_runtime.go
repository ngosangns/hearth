package supervisor

import (
	"log/slog"
	"slices"
	"strings"

	"github.com/ngosangns/hearth/go/internal/catalog"
	"github.com/ngosangns/hearth/go/internal/shared"
	"github.com/ngosangns/hearth/go/internal/state"
)

func (s *ProcessSupervisor) startLocked(serviceID string, operationID *string, options StartOptions) error {
	if s.closing() || s.StopRequested(serviceID) {
		return nil
	}
	if s.isRetired(serviceID) {
		return Errorf("service %s is being removed from the catalog", serviceID)
	}
	if serviceDisabled(s.host.Catalog(), serviceID) {
		return Errorf("service %s is disabled", serviceID)
	}
	profile, err := profileFor(s.host.Catalog(), serviceID)
	if err != nil {
		return err
	}
	current := s.state(serviceID)
	s.active.Lock()
	existing, hasActive := s.actives[serviceID]
	var stopped, exited bool
	if hasActive {
		stopped = existing.stopped
		exited = existing.exited.Load()
	}
	s.active.Unlock()
	if hasActive && !stopped && !exited && (current == nil || current.ActualState != state.ActualFailed) {
		return nil
	}
	if hasActive {
		s.finalize(serviceID, true)
	}
	if current != nil && current.Identity != nil && IsActiveState(current.ActualState) {
		if owned := s.owns(current); owned != nil && *owned {
			return nil
		}
	}
	var retained *state.ProcessIdentity
	if current != nil && s.identityMatchesState(current) && current.Identity != nil && !current.Identity.IsDocker() {
		if owned := s.observedMatches(current.Identity); owned != nil && *owned {
			retained = cloneIdentity(current.Identity)
		}
	}
	if retained == nil {
		retained = s.untrackedSameExecutable(serviceID, &profile)
	}
	var generation uint64
	if retained != nil && !retained.IsDocker() {
		generation = retained.Generation
	} else if current != nil {
		generation = current.Generation + 1
	} else {
		generation = 1
	}
	token, proceed := s.claimStartToken(serviceID)
	if !proceed {
		return nil
	}
	if retained != nil {
		identity := withManagerInstance(retained, s.host.InstanceID())
		if owned := s.ownsIdentity(identity); owned == nil || *owned {
			exitJob := profile.Readiness.IsExit()
			actual := state.ActualRunningUnready
			readiness := state.ReadinessNotReady
			if exitJob {
				actual = state.ActualRunning
				readiness = state.ReadinessUnknown
			}
			running := state.DesiredRunning
			s.transition(serviceID, generation, actual, readiness, Changes{
				Desired:     &running,
				OperationID: operationPatch(operationID),
				Identity:    setv(*identity),
				Error:       clear[string](),
				ExitCode:    clear[int32](),
				ExitedAt:    clear[string](),
			})
			s.attachOutput(serviceID, outputSource(identity, true))
			s.armAdoptedWatch(serviceID, *identity, profile.Command, generation, token)
			return s.readiness(serviceID, &profile, generation, identity, token, operationID, true)
		}
		if token, proceed = s.claimStartToken(serviceID); !proceed {
			return nil
		}
	}

	running := state.DesiredRunning
	s.transition(serviceID, generation, state.ActualPreparing, state.ReadinessUnknown, Changes{
		Desired:         &running,
		OperationID:     operationPatch(operationID),
		Error:           clear[string](),
		ExitCode:        clear[int32](),
		ExitedAt:        clear[string](),
		Identity:        clear[state.ProcessIdentity](),
		ReadinessDetail: clear[string](),
	})
	definition := definitionFor(s.host.Catalog(), serviceID)
	if definition != nil && definition.Artifact != nil {
		if s.options.ArtifactInstaller == nil {
			msg := "artifact installs are not supported by this host"
			s.transitionIfCurrent(serviceID, generation, token, state.ActualFailed, state.ReadinessFailed, Changes{
				Error: setv(msg), OperationID: operationPatch(operationID),
			})
			return Errorf("%s: %s", serviceID, msg)
		}
		sup := s
		err := s.options.ArtifactInstaller.Install(definition, func(line string) {
			if sup.valid(serviceID, generation, token) {
				sup.appendOutput(serviceID, line)
			}
		})
		if err != nil {
			if !s.valid(serviceID, generation, token) || s.closing() {
				return nil
			}
			s.transitionIfCurrent(serviceID, generation, token, state.ActualFailed, state.ReadinessFailed, Changes{
				Error: setv("Install failed: " + err.Error()), OperationID: operationPatch(operationID),
			})
			return asSupervisor(err)
		}
	}
	if !s.valid(serviceID, generation, token) || s.closing() {
		return nil
	}
	slow := len(profile.Preparation) > 0 || profile.PreparationCommand != nil || (definition != nil && definition.Profiles.Build != nil)
	if slow {
		if err := s.claimTCPPort(serviceID, &profile, generation, options.KillUnowned); err != nil {
			return err
		}
	}
	prepFailed := false
	if len(profile.Preparation) > 0 && s.options.Preparation != nil {
		if err := s.options.Preparation.Prepare(serviceID, profile.Preparation); err != nil {
			prepFailed = true
		}
	}
	if !prepFailed && profile.PreparationCommand != nil {
		prep := profile.PreparationCommand
		abort := s.registerAbort(serviceID)
		var ok *bool
		if prep.SerializationKey != nil {
			ok = s.serializedPreparation(abort, *prep.SerializationKey, &prep.Command, prep.Cwd)
		} else if s.options.Probes != nil {
			ok = s.options.Probes.Command(doneCtx{abort.ch}, &prep.Command, prep.Cwd)
		}
		s.releaseAbort(serviceID, abort)
		if ok == nil || !*ok {
			prepFailed = true
		}
	}
	if prepFailed && (!s.valid(serviceID, generation, token) || s.closing()) {
		return nil
	}
	if prepFailed {
		s.transitionIfCurrent(serviceID, generation, token, state.ActualFailed, state.ReadinessFailed, Changes{
			Error: setv("Preparation failed"), OperationID: operationPatch(operationID),
		})
		return Errorf("Preparation failed for %s", serviceID)
	}
	if !s.valid(serviceID, generation, token) || s.closing() {
		return nil
	}
	if definition != nil && definition.Profiles.Build != nil {
		if err := s.build(serviceID, definition, generation, token, operationID); err != nil {
			return err
		}
	}
	if !s.valid(serviceID, generation, token) || s.closing() {
		return nil
	}
	if err := s.claimTCPPort(serviceID, &profile, generation, options.KillUnowned); err != nil {
		return err
	}
	return s.spawnAndWait(serviceID, &profile, generation, token, operationID)
}

func (s *ProcessSupervisor) claimTCPPort(serviceID string, profile *VerifiedProfile, generation uint64, killUnowned bool) error {
	port, ok := readinessTCPPort(&profile.Readiness)
	if !ok || s.options.Probes == nil {
		return nil
	}
	inUse := s.options.Probes.PortInUse(port)
	if inUse == nil || !*inUse {
		return nil
	}
	var reclaimErr error
	if killUnowned {
		reclaimErr = s.reclaimPort(port)
	}
	if !killUnowned {
		held := s.describePortHolders(port)
		msg := "Port " + itoa(int64(port)) + " is held by " + held
		s.transition(serviceID, generation, state.ActualExternallyOwned, state.ReadinessFailed, Changes{Error: setv(msg)})
		return Errorf("%s: port %d is externally owned (held by %s)", serviceID, port, held)
	}
	if reclaimErr == nil {
		return nil
	}
	s.transition(serviceID, generation, state.ActualExternallyOwned, state.ReadinessFailed, Changes{Error: setv(reclaimErr.Error())})
	return asSupervisor(reclaimErr)
}

func (s *ProcessSupervisor) describePortHolders(port uint16) string {
	if s.options.Probes == nil {
		return "an unowned process"
	}
	holders := s.options.Probes.PortHolders(port)
	if holders == nil || len(*holders) == 0 {
		return "an unowned process"
	}
	parts := make([]string, 0, len(*holders))
	for _, h := range *holders {
		if h.Command == "" {
			parts = append(parts, "pid "+itoa(h.Pid))
		} else {
			parts = append(parts, "pid "+itoa(h.Pid)+" ("+h.Command+")")
		}
	}
	return strings.Join(parts, ", ")
}

// reclaimPort signals holder pids only — never the process group. The group
// of an unowned process is untrusted.
func (s *ProcessSupervisor) reclaimPort(port uint16) error {
	for _, signal := range []ProcessSignal{SignalTerm, SignalKill} {
		if holders := s.options.Probes.PortHolders(port); holders != nil {
			for _, holder := range *holders {
				s.options.Process.SignalPID(holder.Pid, holder.StartIdentity, signal)
			}
		}
		deadline := s.nowMillis() + s.options.TerminationGraceMs
		for {
			if inUse := s.options.Probes.PortInUse(port); inUse != nil && !*inUse {
				return nil
			}
			if s.nowMillis() >= deadline {
				break
			}
			s.sleep(s.options.ReadinessBackoffMs)
		}
	}
	return Errorf("Port %d is still held by %s after SIGKILL", port, s.describePortHolders(port))
}

// StopDisabledServices is the daemon lifecycle check for `disabled: true`.
// The tracked process tree is stopped, a port holder that is this service is
// stopped, and any other host process of that service is stopped too: the
// same command, the program a `shell` + `exec` replaced into, or a command
// line that still contains that service's install directory. The exec'd
// program is matched in the directory the shell `cd`s into. An unreadable
// process list is skipped. A different program on the port is left for an
// explicit kill-unowned start.
func (s *ProcessSupervisor) StopDisabledServices() {
	if s.closing() {
		return
	}
	cat := s.host.Catalog()
	if cat == nil {
		return
	}
	var jobs []disabledJob
	for i := range cat.Services {
		if !cat.Services[i].Disabled || s.closing() {
			continue
		}
		id := cat.Services[i].ID
		if err := s.Stop(id, nil); err != nil {
			s.host.RecordBackgroundError("supervisor.disabled", id+": "+err.Error())
		}
		if s.closing() {
			return
		}
		jobs = append(jobs, disabledJob{id: id, queries: s.disabledQueries(id)})
	}
	matches, ok := s.disabledProcessMatches(jobs)
	if !ok {
		return
	}
	for _, job := range jobs {
		if s.closing() {
			return
		}
		job := job
		rows := matches[job.id]
		if err := s.withQueue(job.id, func() error {
			if s.noteServiceHolder(job.id) {
				if err := s.stopLocked(job.id, nil); err != nil {
					return err
				}
			}
			if len(rows) == 0 {
				return nil
			}
			return s.signalMatchedProcesses(job.id, rows)
		}); err != nil {
			s.host.RecordBackgroundError("supervisor.disabled", job.id+": "+err.Error())
		}
	}
}

// batchMatcher answers every disabled service's process query from one table
// read, including the install-directory marker.
type batchMatcher interface {
	matchQueries(queries []serviceProcessQuery) (map[string][]CommandMatch, bool)
}

type disabledJob struct {
	id      string
	queries []serviceProcessQuery
}

// disabledQueries is how a disabled service is found on the host. The catalog
// cwd covers the wrapper. A shell that `cd`s before `exec` also searches that
// directory for the exec'd program and for the install-dir marker.
func (s *ProcessSupervisor) disabledQueries(serviceID string) []serviceProcessQuery {
	fingerprints := s.duplicateFingerprints(serviceID)
	executables := s.duplicateExecutables(serviceID)
	cwd := s.serviceCwd(serviceID)
	profile, err := profileFor(s.host.Catalog(), serviceID)
	if err != nil {
		return []serviceProcessQuery{{
			id: serviceID, fingerprints: fingerprints, executables: executables, cwd: cwd,
		}}
	}
	lived := processCwd(&profile.Command)
	marker, _ := installDirMarker(&profile.Command)
	execFingerprints := s.unsharedFingerprints(serviceID, execTargetFingerprints(&profile.Command))
	if lived == cwd || pathsEqual(lived, cwd) {
		for _, fp := range execFingerprints {
			if !slices.Contains(fingerprints, fp) {
				fingerprints = append(fingerprints, fp)
			}
		}
		return []serviceProcessQuery{{
			id: serviceID, fingerprints: fingerprints, executables: executables, cwd: cwd, marker: marker,
		}}
	}
	livedFingerprints := append([]string{}, execFingerprints...)
	for _, fp := range fingerprints {
		if !slices.Contains(livedFingerprints, fp) {
			livedFingerprints = append(livedFingerprints, fp)
		}
	}
	return []serviceProcessQuery{
		{id: serviceID, fingerprints: fingerprints, executables: executables, cwd: cwd},
		{id: serviceID, fingerprints: livedFingerprints, cwd: lived, marker: marker},
	}
}

// disabledProcessMatches reads every disabled service's host processes in one
// pass when the real process adapter is in use. ok is false when that table
// could not be read; the caller skips the reap rather than guessing.
func (s *ProcessSupervisor) disabledProcessMatches(jobs []disabledJob) (map[string][]CommandMatch, bool) {
	out := map[string][]CommandMatch{}
	if len(jobs) == 0 || s.options.Process == nil {
		return out, true
	}
	// An interface, not the concrete type: a project daemon wraps the default
	// adapter for in-process `shared:` commands.
	if adapter, batches := s.options.Process.(batchMatcher); batches {
		queries := make([]serviceProcessQuery, 0, len(jobs))
		for _, job := range jobs {
			queries = append(queries, job.queries...)
		}
		return adapter.matchQueries(queries)
	}
	for _, job := range jobs {
		var rows []CommandMatch
		seen := map[int64]struct{}{}
		for _, query := range job.queries {
			if len(query.fingerprints) == 0 && len(query.executables) == 0 {
				continue
			}
			matches := s.options.Process.CommandMatches(query.fingerprints, query.executables, query.cwd)
			if matches == nil {
				return nil, false
			}
			for _, row := range *matches {
				if _, ok := seen[row.Pid]; ok {
					continue
				}
				seen[row.Pid] = struct{}{}
				rows = append(rows, row)
			}
		}
		out[job.id] = rows
	}
	return out, true
}

func disabledIDs(cat *catalog.ServiceCatalog) map[string]bool {
	out := map[string]bool{}
	if cat == nil {
		return out
	}
	for i := range cat.Services {
		if cat.Services[i].Disabled {
			out[cat.Services[i].ID] = true
		}
	}
	return out
}

func serviceDisabled(cat *catalog.ServiceCatalog, serviceID string) bool {
	return disabledIDs(cat)[serviceID]
}

func (s *ProcessSupervisor) duplicateFingerprints(serviceID string) []string {
	profile, err := profileFor(s.host.Catalog(), serviceID)
	if err != nil {
		return nil
	}
	fingerprints := []string{NormalizeCommandFingerprint(&profile.Command)}
	if st := s.state(serviceID); st != nil && st.Identity != nil && st.Identity.CommandFingerprint != "" {
		extra := st.Identity.CommandFingerprint
		if !slices.Contains(fingerprints, extra) {
			fingerprints = append(fingerprints, extra)
		}
	}
	return s.unsharedFingerprints(serviceID, fingerprints)
}

// unsharedFingerprints drops every command that another enabled service also
// runs from the same directory. A process matching one of those cannot be told
// apart from that service's own process, so it is not this service's to signal.
func (s *ProcessSupervisor) unsharedFingerprints(serviceID string, fingerprints []string) []string {
	cat := s.host.Catalog()
	profile, err := profileFor(cat, serviceID)
	if err != nil {
		return fingerprints
	}
	dirs := []string{profile.Command.Cwd, processCwd(&profile.Command)}
	shared := map[string]bool{}
	for _, other := range cat.Services {
		if other.ID == serviceID || other.Disabled {
			continue
		}
		theirs, err := profileFor(cat, other.ID)
		if err != nil {
			continue
		}
		sameDir := slices.ContainsFunc(dirs, func(dir string) bool {
			return pathsEqual(dir, theirs.Command.Cwd) || pathsEqual(dir, processCwd(&theirs.Command))
		})
		if !sameDir {
			continue
		}
		for _, fp := range execTargetFingerprints(&theirs.Command) {
			shared[fp] = true
		}
		if st := s.state(other.ID); st != nil && st.Identity != nil {
			shared[st.Identity.CommandFingerprint] = true
		}
	}
	return slices.DeleteFunc(slices.Clone(fingerprints), func(fp string) bool { return shared[fp] })
}

func (s *ProcessSupervisor) serviceCwd(serviceID string) string {
	profile, err := profileFor(s.host.Catalog(), serviceID)
	if err != nil || profile.Command.Cwd == "" {
		return "."
	}
	return profile.Command.Cwd
}

func absoluteArgv0(command *catalog.ServiceCommand) string {
	if command == nil || !command.Command.IsArgv() || len(command.Command.Argv) == 0 {
		return ""
	}
	exe := command.Command.Argv[0]
	if strings.HasPrefix(exe, "/") {
		return exe
	}
	return ""
}

func (s *ProcessSupervisor) duplicateExecutables(serviceID string) []string {
	profile, err := profileFor(s.host.Catalog(), serviceID)
	if err != nil {
		return nil
	}
	exe := absoluteArgv0(&profile.Command)
	if exe == "" {
		return nil
	}
	cat := s.host.Catalog()
	cwd := profile.Command.Cwd
	for _, other := range cat.Services {
		if other.ID == serviceID {
			continue
		}
		otherProfile, oerr := profileFor(cat, other.ID)
		if oerr != nil {
			continue
		}
		otherExe := absoluteArgv0(&otherProfile.Command)
		if otherExe != "" && pathsEqual(otherExe, exe) && pathsEqual(otherProfile.Command.Cwd, cwd) {
			return nil
		}
	}
	return []string{exe}
}

func (s *ProcessSupervisor) untrackedSameExecutable(serviceID string, profile *VerifiedProfile) *state.ProcessIdentity {
	executables := s.duplicateExecutables(serviceID)
	if len(executables) == 0 || s.options.Process == nil {
		return nil
	}
	matches := s.options.Process.CommandMatches(nil, executables, profile.Command.Cwd)
	if matches == nil {
		return nil
	}
	var matched *CommandMatch
	for i := range *matches {
		if (*matches)[i].Pid > 1 {
			m := (*matches)[i]
			matched = &m
			break
		}
	}
	if matched == nil {
		return nil
	}
	generation := uint64(1)
	if st := s.state(serviceID); st != nil {
		generation = st.Generation + 1
	}
	stub := posixIdentity(s.host.InstanceID(), serviceID, generation, s.now(), matched.Pid, matched.Pid, matched.StartIdentity, "")
	insp := s.options.Process.Inspect(stub)
	if insp.Kind != InspectionObserved || insp.Observed == nil || !insp.Observed.Alive || insp.Observed.Record.Posix == nil {
		return nil
	}
	rec := insp.Observed.Record.Posix
	if rec.Pid != matched.Pid || rec.StartIdentity != matched.StartIdentity {
		return nil
	}
	if !ExecutableMatches(rec.CommandLine, executables) {
		return nil
	}
	return posixIdentity(s.host.InstanceID(), serviceID, generation, s.now(), rec.Pid, rec.Pgid, rec.StartIdentity, rec.CommandFingerprint)
}

func (s *ProcessSupervisor) reapDuplicateServiceProcesses(serviceID string, fingerprints []string, cwd string) error {
	executables := s.duplicateExecutables(serviceID)
	if len(fingerprints) == 0 && len(executables) == 0 {
		return nil
	}
	matches := s.options.Process.CommandMatches(fingerprints, executables, cwd)
	if matches == nil {
		return Errorf("%s: could not list processes; refusing to start beside an unchecked duplicate", serviceID)
	}
	return s.signalMatchedProcesses(serviceID, *matches)
}

func (s *ProcessSupervisor) signalMatchedProcesses(serviceID string, matches []CommandMatch) error {
	seen := map[int64]struct{}{}
	var entries []ProcessTreeEntry
	for _, matched := range matches {
		if matched.Pid <= 1 {
			continue
		}
		snap := s.processTree(matched.Pid, matched.StartIdentity)
		switch snap.Kind {
		case SnapshotUnknown:
			return Errorf("%s: the process tree could not be read; refusing to start beside an unchecked duplicate", serviceID)
		case SnapshotAbsent:
			continue
		}
		for _, entry := range snap.Entries {
			if _, ok := seen[entry.Pid]; ok {
				continue
			}
			seen[entry.Pid] = struct{}{}
			entries = append(entries, entry)
		}
	}
	if len(entries) == 0 {
		return nil
	}
	s.signalEntries(entries, SignalTerm)
	deadline := s.nowMillis() + s.options.TerminationGraceMs
	for s.nowMillis() < deadline {
		alive, ok := s.processTreeAlive(entries)
		if !ok {
			return Errorf("%s: a duplicate process's liveness could not be verified", serviceID)
		}
		if !alive {
			return nil
		}
		s.sleep(s.options.ReadinessBackoffMs)
	}
	alive, ok := s.processTreeAlive(entries)
	if !ok {
		return Errorf("%s: a duplicate process's liveness could not be verified", serviceID)
	}
	if !alive {
		return nil
	}
	s.signalEntries(entries, SignalKill)
	alive, ok = s.processTreeAlive(entries)
	if !ok {
		return Errorf("%s: a duplicate process's liveness could not be verified", serviceID)
	}
	if alive {
		var pids []string
		for _, entry := range entries {
			pids = append(pids, itoa(entry.Pid))
		}
		return Errorf("%s still has a duplicate process (pid %s)", serviceID, strings.Join(pids, ", "))
	}
	return nil
}

func (s *ProcessSupervisor) signalEntries(entries []ProcessTreeEntry, signal ProcessSignal) {
	for _, entry := range entries {
		if entry.Pid > 1 {
			s.options.Process.SignalPID(entry.Pid, entry.StartIdentity, signal)
		}
	}
}

func (s *ProcessSupervisor) restartNeedsStop(serviceID string) bool {
	st := s.state(serviceID)
	if st == nil || st.ActualState == state.ActualStopped {
		return false
	}
	switch st.ActualState {
	case state.ActualQueuedStart, state.ActualPreparing, state.ActualStarting:
		return true
	}
	if st.Identity != nil {
		return true
	}
	profile, err := profileFor(s.host.Catalog(), serviceID)
	return err == nil && profile.Command.DockerStopCommand != nil
}

func (s *ProcessSupervisor) noteServiceHolder(serviceID string) bool {
	profile, err := profileFor(s.host.Catalog(), serviceID)
	if err != nil {
		return false
	}
	st := s.state(serviceID)
	if st == nil || st.Identity != nil {
		return false
	}
	port, ok := readinessTCPPort(&profile.Readiness)
	if !ok || s.options.Probes == nil {
		return false
	}
	if inUse := s.options.Probes.PortInUse(port); inUse == nil || !*inUse {
		return false
	}
	holders := s.options.Probes.PortHolders(port)
	if holders == nil {
		return false
	}
	var chosen *PortHolder
	for i := range *holders {
		if s.holderIsService(&(*holders)[i], &profile) {
			h := (*holders)[i]
			chosen = &h
			break
		}
	}
	if chosen == nil {
		return false
	}
	stub := posixIdentity(s.host.InstanceID(), serviceID, st.Generation, s.now(), chosen.Pid, chosen.Pgid, chosen.StartIdentity, "")
	insp := s.options.Process.Inspect(stub)
	if insp.Kind != InspectionObserved || insp.Observed == nil || !insp.Observed.Alive || insp.Observed.Record.Posix == nil {
		return false
	}
	rec := insp.Observed.Record.Posix
	if rec.Pid != chosen.Pid || rec.StartIdentity != chosen.StartIdentity {
		return false
	}
	identity := posixIdentity(s.host.InstanceID(), serviceID, st.Generation, s.now(), rec.Pid, rec.Pgid, rec.StartIdentity, rec.CommandFingerprint)
	// Stopped would make stopLocked return before signalling. Leave that state
	// so restart actually replaces the listener.
	s.transition(serviceID, st.Generation, state.ActualRunningUnready, state.ReadinessNotReady, Changes{
		Identity: setv(*identity), Error: clear[string](),
	})
	return true
}

func (s *ProcessSupervisor) stopLocked(serviceID string, operationID *string) (err error) {
	// Asking to stop retired the probe of a task; a stop that fails re-arms it.
	defer func() {
		if err != nil {
			s.armTaskProbe(serviceID)
		}
	}()
	st := s.state(serviceID)
	if st == nil || st.ActualState == state.ActualStopped {
		return nil
	}
	idle, err := s.exitCommandIsIdle(serviceID, st)
	if err != nil {
		return err
	}
	if idle {
		return nil
	}
	s.active.Lock()
	_, hasActive := s.actives[serviceID]
	s.active.Unlock()
	if st.Identity == nil {
		switch st.ActualState {
		case state.ActualQueuedStart, state.ActualPreparing, state.ActualStarting:
			stopped := state.DesiredStopped
			s.transition(serviceID, st.Generation, state.ActualStopped, state.ReadinessUnknown, Changes{
				Desired: &stopped, OperationID: operationPatch(operationID),
				ExitedAt: setv(s.now()), Error: clear[string](), ExitCode: clear[int32](),
			})
			return nil
		}
		if st.ActualState == state.ActualFailed && !s.hasStopCommand(serviceID) {
			s.stopFailedRow(serviceID, st, operationID)
			return nil
		}
		return s.stopUnowned(serviceID, st, operationID, false)
	}
	owned := s.owns(st)
	if owned == nil || !*owned {
		if owned == nil {
			return s.stopRefused(serviceID, st, Errorf("%s cannot be stopped: the process's liveness could not be verified", serviceID))
		}
		insp := s.options.Process.Inspect(st.Identity)
		switch insp.Kind {
		case InspectionUnknown:
			return s.stopRefused(serviceID, st, Errorf("%s cannot be stopped: the process's liveness could not be verified", serviceID))
		case InspectionObserved:
			if insp.Observed != nil && insp.Observed.Alive {
				if s.identityMatchesState(st) && !st.Identity.IsDocker() {
					if pgid, ok := verifiedPosixPgid(st.Identity, insp); ok {
						return s.stopVerifiedPosix(serviceID, st, st.Identity, pgid, hasActive, operationID)
					}
				}
				break
			}
			fallthrough
		case InspectionGone:
			tree, leader := s.takeActiveTree(serviceID)
			if leader != nil {
				s.reapSecondaryGroups(tree, *leader)
			}
			if st.ActualState == state.ActualFailed {
				s.stopFailedRow(serviceID, st, operationID)
				return nil
			}
			stopped := state.DesiredStopped
			s.transition(serviceID, st.Generation, state.ActualStopped, state.ReadinessUnknown, Changes{
				Desired: &stopped, ExitedAt: setv(s.now()), Error: clear[string](), ExitCode: clear[int32](),
			})
			return nil
		}
		// A failed row whose pid or container name now belongs to something
		// else has nothing of ours left to stop.
		if st.ActualState == state.ActualFailed {
			s.stopFailedRow(serviceID, st, operationID)
			return nil
		}
		s.orphan(st, operationID)
		described := "pid " + itoa(st.Identity.PidValue())
		if st.Identity.IsDocker() && st.Identity.ContainerName != nil {
			described = "container " + *st.Identity.ContainerName
		}
		return Errorf("%s cannot be stopped: the process at %s is no longer owned by this manager", serviceID, described)
	}
	s.transition(serviceID, st.Generation, state.ActualStopping, st.Readiness, Changes{
		Desired: desiredPtr(state.DesiredStopped), OperationID: operationPatch(operationID),
	})
	if hasActive {
		s.active.Lock()
		if a := s.actives[serviceID]; a != nil {
			a.stopped = true
		}
		s.active.Unlock()
	}
	profile, err := profileFor(s.host.Catalog(), serviceID)
	if err != nil {
		return err
	}
	if err := s.terminate(st.Identity, &profile.Command); err != nil {
		return s.stopRefused(serviceID, st, err)
	}
	if hasActive {
		s.active.Lock()
		delete(s.actives, serviceID)
		s.active.Unlock()
	}
	stopped := state.DesiredStopped
	s.transition(serviceID, st.Generation, state.ActualStopped, state.ReadinessUnknown, Changes{
		Desired: &stopped, ExitedAt: setv(s.now()), Error: clear[string](), ExitCode: clear[int32](),
	})
	return nil
}

func (s *ProcessSupervisor) stopVerifiedPosix(serviceID string, st *state.ServiceLifecycleState, identity *state.ProcessIdentity, pgid int64, hasActive bool, operationID *string) error {
	s.transition(serviceID, st.Generation, state.ActualStopping, st.Readiness, Changes{
		Desired: desiredPtr(state.DesiredStopped), OperationID: operationPatch(operationID),
	})
	if hasActive {
		s.active.Lock()
		if a := s.actives[serviceID]; a != nil {
			a.stopped = true
		}
		s.active.Unlock()
	}
	s.detachOutput(serviceID)
	known := s.knownDescendants(serviceID, identity.PidValue())
	if err := s.terminatePosixTree(identity.PidValue(), identity.StartIdentityValue(), pgid, known); err != nil {
		return s.stopRefused(serviceID, st, err)
	}
	if hasActive {
		s.active.Lock()
		delete(s.actives, serviceID)
		s.active.Unlock()
	}
	stopped := state.DesiredStopped
	s.transition(serviceID, st.Generation, state.ActualStopped, state.ReadinessUnknown, Changes{
		Desired: &stopped, ExitedAt: setv(s.now()), Error: clear[string](), ExitCode: clear[int32](),
	})
	return nil
}

func (s *ProcessSupervisor) stopUnowned(serviceID string, st *state.ServiceLifecycleState, operationID *string, forShutdown bool) error {
	profile, err := profileFor(s.host.Catalog(), serviceID)
	if err != nil {
		return err
	}
	command := profile.Command
	if forShutdown && command.DockerStopCommand != nil {
		spec := shared.ShutdownStopCommand(command.DockerStopCommand)
		command.DockerStopCommand = &spec
	}
	if command.DockerStopCommand == nil {
		reason := "it is owned externally"
		if st.ActualState == state.ActualExternallyOwned {
			if st.Error != nil {
				reason = *st.Error
			} else {
				reason = "its port is held by a process this manager does not own"
			}
		}
		return Errorf("%s cannot be stopped: %s, and its catalog declares no `stop` command", serviceID, reason)
	}
	supported, stopErr := s.options.Process.StopContainer(&command, func(string) {})
	if !supported {
		return Errorf("%s cannot be stopped: this process adapter has no stop command support", serviceID)
	}
	if stopErr != nil {
		return asSupervisor(stopErr)
	}
	s.detachOutput(serviceID)
	stopped := state.DesiredStopped
	s.transition(serviceID, st.Generation, state.ActualStopped, state.ReadinessUnknown, Changes{
		Desired: &stopped, OperationID: operationPatch(operationID),
		ExitedAt: setv(s.now()), Error: clear[string](), ExitCode: clear[int32](),
	})
	return nil
}

func (s *ProcessSupervisor) hasStopCommand(serviceID string) bool {
	profile, err := profileFor(s.host.Catalog(), serviceID)
	return err == nil && profile.Command.DockerStopCommand != nil
}

// stopFailedRow records that a failed service with no process of ours is no
// longer wanted, so nothing brings it back. Whatever else holds its port is
// named on the row and left running.
func (s *ProcessSupervisor) stopFailedRow(serviceID string, st *state.ServiceLifecycleState, operationID *string) {
	note := clear[string]()
	if profile, err := profileFor(s.host.Catalog(), serviceID); err == nil && s.options.Probes != nil {
		if port, ok := readinessTCPPort(&profile.Readiness); ok {
			if inUse := s.options.Probes.PortInUse(port); inUse != nil && *inUse {
				note = setv("Port " + itoa(int64(port)) + " is held by " + s.describePortHolders(port) + ", which hearth does not own and did not stop")
			}
		}
	}
	stopped := state.DesiredStopped
	s.transition(serviceID, st.Generation, state.ActualStopped, state.ReadinessUnknown, Changes{
		Desired: &stopped, OperationID: operationPatch(operationID), Identity: clear[state.ProcessIdentity](),
		ExitedAt: setv(s.now()), Error: note, ExitCode: clear[int32](),
	})
}

func (s *ProcessSupervisor) spawnAndWait(serviceID string, profile *VerifiedProfile, generation, token uint64, operationID *string) error {
	running := state.DesiredRunning
	s.transition(serviceID, generation, state.ActualStarting, state.ReadinessNotReady, Changes{
		Desired: &running, OperationID: operationPatch(operationID), Identity: clear[state.ProcessIdentity](),
	})
	if !s.valid(serviceID, generation, token) || s.closing() {
		return nil
	}
	fingerprint := NormalizeCommandFingerprint(&profile.Command)
	s.matchersMu.Lock()
	delete(s.matchers, serviceID)
	delete(s.noLogMatcher, serviceID)
	s.matchersMu.Unlock()
	onOutput := func(data string) {
		if s.valid(serviceID, generation, token) {
			s.appendOutput(serviceID, data)
		}
	}
	input := SpawnInput{Command: profile.Command, CommandFingerprint: fingerprint, ServiceID: serviceID}
	slog.Debug("spawning service", "service", serviceID, "generation", generation, "fingerprint", fingerprint)
	isContainer := catalog.IsContainerCommand(&profile.Command)
	var managed *ManagedProcess
	var spawnErr error
	if isContainer {
		s.composeStart.Lock()
		managed, spawnErr = s.options.Process.Spawn(input, onOutput)
		s.composeStart.Unlock()
	} else {
		managed, spawnErr = s.options.Process.Spawn(input, onOutput)
	}
	if spawnErr != nil {
		slog.Error("spawn failed", "service", serviceID, "generation", generation, "err", spawnErr)
		if !s.valid(serviceID, generation, token) || s.closing() {
			return nil
		}
		s.transitionIfCurrent(serviceID, generation, token, state.ActualFailed, state.ReadinessFailed, Changes{
			Error: setv(spawnErr.Error()), OperationID: operationPatch(operationID), Identity: clear[state.ProcessIdentity](),
		})
		return asSupervisor(spawnErr)
	}
	definition := definitionFor(s.host.Catalog(), serviceID)
	if (isTaskCommand(&profile.Readiness) || isExternalTask(definition, profile)) && !managed.Record.IsDocker() {
		if managed.Record.Posix == nil {
			return Errorf("%s task did not spawn a process", serviceID)
		}
		rec := managed.Record.Posix
		taskID := posixIdentity(s.host.InstanceID(), serviceID, generation, s.now(), rec.Pid, rec.Pgid, rec.StartIdentity, rec.CommandFingerprint)
		s.transition(serviceID, generation, state.ActualRunningUnready, state.ReadinessNotReady, Changes{
			Identity: clear[state.ProcessIdentity](),
		})
		err := s.awaitExternalTask(serviceID, profile, generation, token, operationID, managed.Exited)
		if err != nil || !s.valid(serviceID, generation, token) {
			if terr := s.terminate(taskID, &profile.Command); terr != nil {
				s.reportTerminateFailure(serviceID, terr)
				if err != nil {
					return Errorf("%s; the task process could not be stopped: %s", err.Error(), terr.Error())
				}
				return terr
			}
		}
		if err == nil {
			s.armTaskProbe(serviceID)
		}
		return err
	}
	identity := identityFromRecord(s.host.InstanceID(), serviceID, generation, s.now(), managed.Record)
	if identity == nil {
		return Errorf("%s spawn did not report a process", serviceID)
	}
	if !s.valid(serviceID, generation, token) {
		s.reportTerminateFailure(serviceID, s.terminate(identity, &profile.Command))
		return nil
	}
	s.trackSpawned(serviceID, profile.Command, *identity, generation, token, managed.Exited)
	s.attachOutput(serviceID, outputSource(identity, false))
	exitJob := profile.Readiness.IsExit()
	actual := state.ActualRunningUnready
	readiness := state.ReadinessNotReady
	if exitJob {
		actual = state.ActualRunning
		readiness = state.ReadinessUnknown
	}
	s.transition(serviceID, generation, actual, readiness, Changes{Identity: setv(*identity)})
	var stored *state.ProcessIdentity
	if st := s.state(serviceID); st != nil {
		stored = st.Identity
	}
	return s.readiness(serviceID, profile, generation, stored, token, operationID, false)
}
