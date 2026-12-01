// This Source Code Form is subject to the terms of the Mozilla Public
// License, v. 2.0. If a copy of the MPL was not distributed with this
// file, You can obtain one at https://mozilla.org/MPL/2.0/.

package run

// The mission/objective layer — the quest log (attention), deliberately NOT a memory
// test (humans get a quest log too; remembering the task list was never the hard part).
// It gives the Wawa its current objective and a DIRECTION to it; what it must actually
// hold in memory is the non-perceptual knowledge a mission needs (a PIN), never the
// mission's existence or its bearing. Modelled on a modern RPG (Arknights: Endfield):
// one active mission, a queue behind it, only the CURRENT objective revealed.

// Objective is one step of a mission. Target drives the direction+distance shown; the
// full objective list is hidden — only the first not-done one (Current) is ever shown,
// so completing a step REVEALS the next (the phase transition is diegetic).
type Objective struct {
	Name      string // agent-facing: "fetch the key at the foot of the great mountain"
	Target    [2]int // cell the direction/distance point at
	HasTarget bool
	Done      bool
}

// Mission is a container of ordered objectives. Main missions auto-chain (the next
// main activates when one completes); side missions never auto-activate (the Wawa
// picks). The whole mission (its later objectives) is not revealed until reached.
type Mission struct {
	ID         string
	Name       string // "Unlock the strange device"
	Detail     string // one-line flavor/context
	Main       bool   // main (auto-chains) vs side (picked)
	Status     MissionStatus
	Objectives []Objective
}

// Current returns the first not-done objective, or nil if the mission is complete.
func (m *Mission) Current() *Objective {
	for i := range m.Objectives {
		if !m.Objectives[i].Done {
			return &m.Objectives[i]
		}
	}
	return nil
}

// completeCurrent marks the current objective done; reports whether that finished the
// mission (no objectives left).
func (m *Mission) completeCurrent() (missionDone bool) {
	o := m.Current()
	if o == nil {
		return true
	}
	o.Done = true
	return m.Current() == nil
}

// MissionStatus is where a mission sits in the log.
type MissionStatus int

const (
	Pending       MissionStatus = iota // discovered, not the current focus
	ActiveMission                      // the one being pursued now (at most one); drives the bearing
	DoneMission                        // completed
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

// MissionLog is the quest log: an ordered list with at most one active mission. The
// first discovered mission is auto-activated ("the first goal is free"); later ones
// land Pending.
type MissionLog struct {
	missions []*Mission
}

func NewMissionLog() *MissionLog { return &MissionLog{} }

// Add appends a newly discovered mission (Pending) and returns it; a duplicate ID is
// ignored (returns the existing). If nothing is active yet, the new one auto-activates.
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

// Activate makes the named mission current, demoting any other active one to Pending.
// A done mission cannot be re-activated. Reports whether it happened.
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

// CompleteActiveObjective advances the active mission by one objective. If that was
// the last, the mission is marked Done and the next MAIN pending mission auto-activates
// (sidequests never auto-activate — the caller prompts the Wawa to pick). Returns
// whether the mission finished and the mission (if any) now active.
func (l *MissionLog) CompleteActiveObjective() (missionDone bool, nowActive *Mission) {
	m := l.Active()
	if m == nil {
		return false, nil
	}
	if !m.completeCurrent() {
		return false, m // mission continues; the next objective is now Current
	}
	m.Status = DoneMission
	for _, o := range l.missions {
		if o.Status == Pending && o.Main {
			o.Status = ActiveMission
			return true, o
		}
	}
	return true, nil // mission done, no main pending → caller may prompt to pick a side mission
}

// Active returns the current mission, or nil.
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
// slices are fresh; the *Mission values are shared (read-only for callers).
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
