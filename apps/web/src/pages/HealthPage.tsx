import { useState } from 'react';
import { api } from '../api/endpoints';
import { isModuleDisabledError } from '../api/errors';
import { Card, PageHeader } from '../components/Card';
import { EmptyState, ErrorState, LoadingState, ModuleDisabledState } from '../components/states';
import { t } from '../i18n/messages';
import { formatDateTime, formatWeight, percent } from '../utils/format';
import { isSameLocalDate, todayDateString } from '../utils/date';
import { mealTypeLabel } from '../utils/labels';
import { useAsync } from '../utils/useAsync';

export function HealthPage() {
  const [date, setDate] = useState('');
  const { data, loading, error, reload } = useAsync(async () => {
    const [goal, meals, workouts, weights] = await Promise.all([
      api.getHealthGoal(),
      api.listMeals({ date: date || undefined, limit: 20 }),
      api.listWorkouts({ date: date || undefined, limit: 20 }),
      api.listWeights({ limit: 20 }),
    ]);
    return { goal, meals, workouts, weights };
  }, [date]);

  const focusDate = date || todayDateString();
  const mealsToday = data
    ? data.meals.items.filter((meal) => isSameLocalDate(meal.recordedAt, focusDate)).length
    : 0;
  const workoutMinutesToday = data
    ? data.workouts.items
        .filter((workout) => isSameLocalDate(workout.recordedAt, focusDate))
        .reduce((sum, workout) => sum + workout.durationMinutes, 0)
    : 0;

  return (
    <div className="page">
      <PageHeader
        title={t('health.title')}
        subtitle={t('health.subtitle')}
        actions={
          <div className="field" style={{ minWidth: 200 }}>
            <label className="field-label" htmlFor="health-date-filter">
              {t('health.filterDate')}
            </label>
            <div style={{ display: 'flex', gap: 'var(--space-2)', alignItems: 'center' }}>
              <input
                id="health-date-filter"
                className="input"
                type="date"
                value={date}
                onChange={(event) => setDate(event.target.value)}
              />
              <button
                type="button"
                className="btn btn-ghost btn-sm"
                onClick={() => setDate('')}
                disabled={!date}
              >
                {t('health.filterAll')}
              </button>
            </div>
            <div className="stat-hint">{t('health.filterHint')}</div>
          </div>
        }
      />

      {loading && !data ? <LoadingState rows={8} /> : null}

      {error && !data && isModuleDisabledError(error) ? (
        <Card title={t('health.title')}>
          <ModuleDisabledState module="health" />
        </Card>
      ) : null}

      {error && !data && !isModuleDisabledError(error) ? (
        <ErrorState error={error} onRetry={reload} />
      ) : null}

      {data ? (
        <>
          <Card title={t('health.goal')}>
            {data.goal.mealCountTarget === null && data.goal.workoutMinutesTarget === null ? (
              <EmptyState title={t('health.goalNotSet')} />
            ) : (
              <div className="grid grid-2">
                <div>
                  <div className="stat-label">{t('health.mealTarget')}</div>
                  <div className="stat-value" style={{ fontSize: 'var(--text-xl)' }}>
                    {mealsToday} / {data.goal.mealCountTarget ?? '—'} {t('health.times')}
                  </div>
                  <div className="progress">
                    <div
                      className="progress-fill"
                      style={{ width: `${percent(mealsToday, data.goal.mealCountTarget)}%` }}
                    />
                  </div>
                </div>
                <div>
                  <div className="stat-label">{t('health.workoutTarget')}</div>
                  <div className="stat-value" style={{ fontSize: 'var(--text-xl)' }}>
                    {workoutMinutesToday} / {data.goal.workoutMinutesTarget ?? '—'}{' '}
                    {t('health.minutes')}
                  </div>
                  <div className="progress">
                    <div
                      className="progress-fill"
                      style={{
                        width: `${percent(workoutMinutesToday, data.goal.workoutMinutesTarget)}%`,
                      }}
                    />
                  </div>
                </div>
              </div>
            )}
          </Card>

          <div className="grid grid-3">
            <Card title={t('health.meals')} subtitle={`${data.meals.items.length} 条`}>
              {data.meals.items.length === 0 ? (
                <EmptyState title={t('health.emptyMeals')} />
              ) : (
                <ul className="list">
                  {data.meals.items.map((meal) => (
                    <li className="list-row" key={meal.id}>
                      <div className="list-main">
                        <div className="list-title">{meal.content}</div>
                        <div className="list-meta">
                          <span>{mealTypeLabel(meal.mealType)}</span>
                          <span>{formatDateTime(meal.recordedAt)}</span>
                        </div>
                      </div>
                    </li>
                  ))}
                </ul>
              )}
            </Card>

            <Card title={t('health.workouts')} subtitle={`${data.workouts.items.length} 条`}>
              {data.workouts.items.length === 0 ? (
                <EmptyState title={t('health.emptyWorkouts')} />
              ) : (
                <ul className="list">
                  {data.workouts.items.map((workout) => (
                    <li className="list-row" key={workout.id}>
                      <div className="list-main">
                        <div className="list-title">{workout.workoutType}</div>
                        <div className="list-meta">
                          <span>
                            {workout.durationMinutes} {t('health.minutes')}
                          </span>
                          <span>{formatDateTime(workout.recordedAt)}</span>
                        </div>
                      </div>
                    </li>
                  ))}
                </ul>
              )}
            </Card>

            <Card title={t('health.weights')} subtitle={`${data.weights.items.length} 条`}>
              {data.weights.items.length === 0 ? (
                <EmptyState title={t('health.emptyWeights')} />
              ) : (
                <ul className="list">
                  {data.weights.items.map((weight) => (
                    <li className="list-row" key={weight.id}>
                      <div className="list-main">
                        <div className="list-title">{formatWeight(weight.weightX10)}</div>
                        <div className="list-meta">
                          <span>{formatDateTime(weight.recordedAt)}</span>
                        </div>
                      </div>
                    </li>
                  ))}
                </ul>
              )}
            </Card>
          </div>
        </>
      ) : null}
    </div>
  );
}
