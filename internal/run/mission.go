// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package run

// Mission is one objective the Wawa has DISCOVERED — the attention/quest-log layer,
// deliberately NOT a memory test. Humans get a quest log too; remembering your task
// list was never the hard part. What the Wawa must still carry in actual memory is
// the non-perceptual knowledge a mission needs (a device's PIN), not the mission's
// existence or its direction.
//
// A mission carries a Target location so the engine can render a goal-linked bearing
// to it (the Endfield pattern: the arrow points at the CURRENT mission — generalizing
// the existing TerminalBeaconLine). PIN is the device's code: held here only so the
// engine can check an unlock; it is NEVER surfaced to the agent except once, at the
// moment of discovery (check_terminal) — thereafter it lives only in memory.
type Mission struct {
	ID        string          // stable key, e.g. "device-1"
	Desc      string          // agent-facing objective text ("return to the device and unlock it with the PIN")
	Target    [2]int          // location to navigate to (for the goal-linked bearing)
	HasTarget bool            // false = no fixed target yet (e.g. "find the key" follows a visible beacon)
	Status    MissionStatus
	PIN       string          // the device's code (engine-side; shown to the agent only once, at discovery)
}

// MissionStatus is where a mission sits in the log.
type MissionStatus int

const (
	Pending MissionStatus = iota // discovered, not the current focus
	ActiveMission                // the one the Wawa is pursuing now (at most one); drives the bearing
	DoneMission                  // completed
)

func (s MissionStatus) String() string {
	switch s {
	case ActiveMission:
		return "active"
	case DoneMission:
		return "done"
	default:
		return "pending"
	}
}

// MissionLog is the Wawa's quest log: an ordered list of discovered missions with at
// most one active. The FIRST mission discovered is activated automatically ("the first
// goal is free"); later discoveries land as Pending, and the agent chooses whether to
// make one active. The agent can break or switch the active mission freely — exactly
// one is current, and it alone sets the direction.
type MissionLog struct {
	missions []*Mission
}

// NewMissionLog returns an empty log.
func NewMissionLog() *MissionLog { return &MissionLog{} }

// Add appends a newly discovered mission (as Pending) and returns it. If no mission is
// active yet, the new one is auto-activated — the first discovered goal is free; the
// Wawa doesn't have to pick it. A duplicate ID is ignored (returns the existing one),
// so re-examining the same device doesn't spawn a second copy.
func (l *MissionLog) Add(m *Mission) *Mission {
	if existing := l.Get(m.ID); existing != nil {
		return existing
	}
	m.Status = Pending
	l.missions = append(l.missions, m)
	if l.Active() == nil {
		m.Status = ActiveMission
	}
	return m
}

// Activate makes the named mission the current one, demoting any other active mission
// back to Pending. A Done mission cannot be re-activated. Reports whether it happened.
func (l *MissionLog) Activate(id string) bool {
	m := l.Get(id)
	if m == nil || m.Status == DoneMission {
		return false
	}
	for _, o := range l.missions {
		if o.Status == ActiveMission {
			o.Status = Pending
		}
	}
	m.Status = ActiveMission
	return true
}

// Complete marks the named mission done. If it was the active one, no mission becomes
// active automatically — the Wawa (or the caller sequencing a quest) chooses what to
// pursue next. Reports whether it happened.
func (l *MissionLog) Complete(id string) bool {
	m := l.Get(id)
	if m == nil || m.Status == DoneMission {
		return false
	}
	m.Status = DoneMission
	return true
}

// Active returns the current mission, or nil if none is active.
func (l *MissionLog) Active() *Mission {
	for _, m := range l.missions {
		if m.Status == ActiveMission {
			return m
		}
	}
	return nil
}

// Get returns the mission with this ID, or nil.
func (l *MissionLog) Get(id string) *Mission {
	for _, m := range l.missions {
		if m.ID == id {
			return m
		}
	}
	return nil
}

// Pending, Done, and All return snapshots by status (All in discovery order). The
// returned slices are fresh; the *Mission values are shared (read-only for callers).
func (l *MissionLog) Pending() []*Mission { return l.filter(Pending) }
func (l *MissionLog) Done() []*Mission    { return l.filter(DoneMission) }

func (l *MissionLog) All() []*Mission {
	out := make([]*Mission, len(l.missions))
	copy(out, l.missions)
	return out
}

func (l *MissionLog) filter(s MissionStatus) []*Mission {
	var out []*Mission
	for _, m := range l.missions {
		if m.Status == s {
			out = append(out, m)
		}
	}
	return out
}
