package httpapi

import (
	"net/http"

	"github.com/loaapp/arbor/domain"
	"github.com/loaapp/arbor/usecase"
)

// listSchedules is GET /v1/admin/apps/{app}/schedules: the app's schedules
// (usecase.ReadSchedulesResult), each declared one with its setting, its
// next run, its last run and its recent firings.
func (s *Server) listSchedules(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	if s.deps.ReadSchedules == nil {
		return domain.New("unavailable.schedules", "this node does not read schedules")
	}
	res, err := s.deps.ReadSchedules.Do(r.Context(), r.PathValue("app"))
	if err != nil {
		return err
	}
	WriteJSON(w, http.StatusOK, res)
	return nil
}

// pauseSchedule is POST /v1/admin/apps/{app}/schedules/{name}/pause: the
// schedule's paused written in the environment document; 200 with the
// schedule as the listing reads it.
func (s *Server) pauseSchedule(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	return s.setPaused(w, r, true)
}

// resumeSchedule is POST …/schedules/{name}/resume: paused removed.
func (s *Server) resumeSchedule(w http.ResponseWriter, r *http.Request, _ domain.Caller) error {
	return s.setPaused(w, r, false)
}

func (s *Server) setPaused(w http.ResponseWriter, r *http.Request, paused bool) error {
	if s.deps.PauseSchedule == nil || s.deps.ReadSchedules == nil {
		return domain.New("unavailable.schedules", "this node does not pause schedules")
	}
	app, name := r.PathValue("app"), r.PathValue("name")
	if !domain.ValidScheduleName(name) {
		return domain.Invalid("malformed schedule name", domain.FieldDetail("name", domain.CodeScheduleName, "a schedule's name matches "+domain.ScheduleNamePattern))
	}
	done, err := s.deps.PauseSchedule.Do(r.Context(), app, name, paused)
	if err != nil {
		return err
	}
	res, err := s.deps.ReadSchedules.Do(r.Context(), app)
	if err != nil {
		return err
	}
	for _, v := range res.Schedules {
		if v.Name == name {
			ans := ScheduleAnswer{ScheduleView: v, ModuleHoldCleared: done.ModuleResumed}
			if done.PausedBySettings {
				ans.StillPausedBy = "overrides"
			}
			WriteJSON(w, http.StatusOK, ans)
			return nil
		}
	}
	return domain.New(usecase.CodeScheduleNotFound, "app "+app+" declares no schedule "+name)
}

// ScheduleAnswer is a pause's or resume's answer: the schedule as the
// listing reads it, and, after a resume, what the resume did beyond the
// settings: ModuleHoldCleared when it lifted the schedules module's own hold
// (a partition's erase paused it there), StillPausedBy "overrides" when the
// overrides document still pauses the schedule (schedule.<name>.paused is
// set there, and only a change there resumes it).
type ScheduleAnswer struct {
	usecase.ScheduleView
	ModuleHoldCleared bool   `json:"module_hold_cleared,omitempty"`
	StillPausedBy     string `json:"still_paused_by,omitempty"`
}
