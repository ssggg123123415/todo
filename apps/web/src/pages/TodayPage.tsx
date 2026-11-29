import { api } from '../api/endpoints';
import type { TodayFinanceSection, TodayHealthSection, TodayTaskSection } from '../api/types';
import { Card, PageHeader } from '../components/Card';
import { EmptyState, ErrorState, LoadingState, ModuleDisabledState } from '../components/states';
import { t } from '../i18n/messages';
import { Link } from '../router/RouterProvider';
import { tasksPath } from '../router/paths';
import { formatCents, formatDate, formatWeight } from '../utils/format';
import { budgetStatusLabel, priorityLabel } from '../utils/labels';
import { useAsync } from '../utils/useAsync';

interface SectionProps {
  onRetry: () => void;
}

function TodayTasks({ section, onRetry }: { section: TodayTaskSection } & SectionProps) {
  const title = t('today.tasks');
  if (section.status === 'disabled') {
    return (
      <Card title={title}>
        <ModuleDisabledState module="tasks" />
      </Card>
    );
  }
  if (section.status === 'unavailable') {
    return (
      <Card title={title}>
        <ErrorState error={section.error ?? null} onRetry={onRetry} />
      </Card>
    );
  }

  const items = section.items ?? [];
  return (
    <Card
      title={title}
      subtitle={`${section.total ?? items.length} 项`}
      action={
        <Link className="btn btn-ghost btn-sm" to={tasksPath({ scope: 'due' })}>
          {t('today.viewAll')}
        </Link>
      }
    >
      {items.length === 0 ? (
        <EmptyState title={t('today.noTasks')} />
      ) : (
        <ul className="list">
          {items.map((task) => (
            <li className="list-row" key={task.id}>
              <div className="list-main">
                <Link className="list-title" to={tasksPath({ taskId: task.id })}>
                  {task.title}
                </Link>
                <div className="list-meta">
                  <span>{task.dueDate ? formatDate(task.dueDate) : t('tasks.noDue')}</span>
                  {task.priority !== 'none' ? (
                    <span className={`badge badge-${task.priority}`}>
                      {priorityLabel(task.priority)}
                    </span>
                  ) : null}
                </div>
              </div>
            </li>
          ))}
        </ul>
      )}
    </Card>
  );
}

function TodayFinance({ section, onRetry }: { section: TodayFinanceSection } & SectionProps) {
  const title = t('today.finance');
  if (section.status === 'disabled') {
    return (
      <Card title={title}>
        <ModuleDisabledState module="finance" />
      </Card>
    );
  }
  if (section.status === 'unavailable') {
    return (
      <Card title={title}>
        <ErrorState error={section.error ?? null} onRetry={onRetry} />
      </Card>
    );
  }

  const budget = section.budget;

  return (
    <Card
      title={title}
      action={
        <Link className="btn btn-ghost btn-sm" to="/finance">
          {t('today.viewAll')}
        </Link>
      }
    >
      <div className="stat-label">{t('today.balance')}</div>
      <div className="stat-value">
        {section.balanceCents === null || section.balanceCents === undefined
          ? t('today.needsSetup')
          : formatCents(section.balanceCents)}
      </div>
      <div className="stat-hint">
        {budget
          ? `${t('today.budget')} · ${budgetStatusLabel(budget.status)} · ${formatCents(
              budget.amountCents,
            )}${
              budget.status === 'active'
                ? ` · ${t('finance.remaining')} ${
                    budget.remainingCents === null || budget.remainingCents === undefined
                      ? t('common.none')
                      : formatCents(budget.remainingCents)
                  }`
                : ''
            }`
          : t('today.noBudget')}
      </div>
    </Card>
  );
}

function TodayHealth({ section, onRetry }: { section: TodayHealthSection } & SectionProps) {
  const title = t('today.health');
  if (section.status === 'disabled') {
    return (
      <Card title={title}>
        <ModuleDisabledState module="health" />
      </Card>
    );
  }
  if (section.status === 'unavailable') {
    return (
      <Card title={title}>
        <ErrorState error={section.error ?? null} onRetry={onRetry} />
      </Card>
    );
  }

  return (
    <Card
      title={title}
      action={
        <Link className="btn btn-ghost btn-sm" to="/health">
          {t('today.viewAll')}
        </Link>
      }
    >
      <ul className="list">
        <li className="list-row">
          <div className="list-main">
            <div className="stat-label">{t('today.meals')}</div>
          </div>
          <div className="list-side">
            {section.mealCountActual}
            {section.mealCountTarget ? ` / ${section.mealCountTarget}` : ''} {t('health.times')}
          </div>
        </li>
        <li className="list-row">
          <div className="list-main">
            <div className="stat-label">{t('today.workoutMinutes')}</div>
          </div>
          <div className="list-side">
            {section.workoutMinutesActual}
            {section.workoutMinutesTarget ? ` / ${section.workoutMinutesTarget}` : ''}{' '}
            {t('health.minutes')}
          </div>
        </li>
        <li className="list-row">
          <div className="list-main">
            <div className="stat-label">{t('today.latestWeight')}</div>
          </div>
          <div className="list-side">
            {section.latestWeight ? formatWeight(section.latestWeight.weightX10) : '—'}
          </div>
        </li>
      </ul>
    </Card>
  );
}

export function TodayPage() {
  const { data, loading, error, reload } = useAsync(() => api.getToday(), []);

  return (
    <div className="page">
      <PageHeader
        title={t('today.title')}
        subtitle={data ? `${formatDate(data.date)} · ${data.timezone}` : t('today.subtitle')}
        actions={
          <Link className="btn btn-primary" to="/capture">
            {t('today.capture')}
          </Link>
        }
      />

      {loading && !data ? <LoadingState rows={6} /> : null}
      {error && !data ? <ErrorState error={error} onRetry={reload} /> : null}

      {data ? (
        data.tasks.status === 'disabled' &&
        data.finance.status === 'disabled' &&
        data.health.status === 'disabled' ? (
          <Card>
            <EmptyState
              title={t('today.allDisabled')}
              description={t('today.allDisabledHint')}
              action={
                <Link className="btn btn-primary btn-sm" to="/settings">
                  {t('today.goSettings')}
                </Link>
              }
            />
          </Card>
        ) : (
          <div className="grid grid-3">
            <TodayTasks section={data.tasks} onRetry={reload} />
            <TodayFinance section={data.finance} onRetry={reload} />
            <TodayHealth section={data.health} onRetry={reload} />
          </div>
        )
      ) : null}
    </div>
  );
}
