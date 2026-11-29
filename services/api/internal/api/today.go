package api

import (
	"net/http"
	"time"
)

func (s *Server) handleToday(w http.ResponseWriter, r *http.Request) error {
	session, apiErr := s.authenticate(r)
	if apiErr != nil {
		return apiErr
	}
	now, location, apiErr := ownerClock(session)
	if apiErr != nil {
		return apiErr
	}
	today := now.Format("2006-01-02")
	date := r.URL.Query().Get("date")
	if date == "" {
		date = today
	} else if apiErr := validateDate(date, "date"); apiErr != nil {
		return apiErr
	}
	nowTime := "23:59"
	if date == today {
		nowTime = now.Format("15:04")
	}

	writeJSON(w, s.logger, http.StatusOK, map[string]any{
		"date":     date,
		"timezone": session.OwnerTimezone,
		"tasks":    s.todayTasksBlock(r, date, nowTime),
		"finance":  s.todayFinanceBlock(r, date, location),
		"health":   s.todayHealthBlock(r, date, location),
	})
	return nil
}

func (s *Server) todayTasksBlock(r *http.Request, date, nowTime string) map[string]any {
	enabled, err := s.store.ModuleEnabled(r.Context(), "tasks")
	if err != nil {
		s.logger.Error("today tasks module check failed", "err", err)
		return unavailableBlock()
	}
	if !enabled {
		return map[string]any{"status": "disabled"}
	}
	items, total, err := s.store.TodayTasks(r.Context(), date, nowTime, 20)
	if err != nil {
		s.logger.Error("today tasks query failed", "err", err)
		return unavailableBlock()
	}
	return map[string]any{"status": "ok", "items": items, "total": total}
}

func (s *Server) todayFinanceBlock(r *http.Request, date string, location *time.Location) map[string]any {
	enabled, err := s.store.ModuleEnabled(r.Context(), "finance")
	if err != nil {
		s.logger.Error("today finance module check failed", "err", err)
		return unavailableBlock()
	}
	if !enabled {
		return map[string]any{"status": "disabled"}
	}
	aggregate, err := s.store.FinanceAggregate(r.Context(), date, location)
	if err != nil {
		s.logger.Error("today finance query failed", "err", err)
		return unavailableBlock()
	}
	return map[string]any{
		"status":       "ok",
		"balanceCents": aggregate.BalanceCents,
		"needsSetup":   aggregate.NeedsSetup,
		"budget":       aggregate.Budget,
	}
}

func (s *Server) todayHealthBlock(r *http.Request, date string, location *time.Location) map[string]any {
	enabled, err := s.store.ModuleEnabled(r.Context(), "health")
	if err != nil {
		s.logger.Error("today health module check failed", "err", err)
		return unavailableBlock()
	}
	if !enabled {
		return map[string]any{"status": "disabled"}
	}
	goal, err := s.store.GetHealthGoal(r.Context())
	if err != nil {
		s.logger.Error("today health goal query failed", "err", err)
		return unavailableBlock()
	}
	from, to, apiErr := dayBounds(date, location)
	if apiErr != nil {
		return unavailableBlock()
	}
	actuals, err := s.store.HealthActuals(r.Context(), from, to)
	if err != nil {
		s.logger.Error("today health actuals query failed", "err", err)
		return unavailableBlock()
	}

	var latestWeight any
	if actuals.LatestWeightX10 != nil {
		latestWeight = map[string]any{
			"weightX10":  *actuals.LatestWeightX10,
			"recordedAt": *actuals.LatestWeightRecordedAt,
		}
	}
	return map[string]any{
		"status":               "ok",
		"mealCountTarget":      goal.MealCountTarget,
		"mealCountActual":      actuals.MealCount,
		"workoutMinutesTarget": goal.WorkoutMinutesTarget,
		"workoutMinutesActual": actuals.WorkoutMinutes,
		"latestWeight":         latestWeight,
	}
}

func unavailableBlock() map[string]any {
	return map[string]any{
		"status": "unavailable",
		"error": map[string]any{
			"code":    CodeInternal,
			"message": "block temporarily unavailable",
		},
	}
}
