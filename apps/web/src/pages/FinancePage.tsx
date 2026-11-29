import { useEffect, useState, type FormEvent } from 'react';
import { api } from '../api/endpoints';
import { isModuleDisabledError } from '../api/errors';
import type {
  Budget,
  FinanceAggregate,
  LedgerCreate,
  LedgerEntry,
  LedgerWriteResponse,
} from '../api/types';
import { Card, PageHeader } from '../components/Card';
import { EmptyState, ErrorState, LoadingState, ModuleDisabledState } from '../components/states';
import { useHost } from '../host/HostProvider';
import { t } from '../i18n/messages';
import { currentMonthRange, todayDateString } from '../utils/date';
import { errorMessage } from '../utils/errorText';
import { formatCents, formatDate, formatDateTime, percent } from '../utils/format';
import { budgetStatusLabel, sourceLabel } from '../utils/labels';
import { useAsync } from '../utils/useAsync';

function toCents(value: string): number | null {
  const amount = Number(value);
  if (!Number.isFinite(amount) || amount <= 0) return null;
  const cents = Math.round(amount * 100);
  return cents > 0 ? cents : null;
}

interface EntryFormProps {
  readOnly: boolean;
  onSaved: (response: LedgerWriteResponse) => void;
}

function EntryForm({ readOnly, onSaved }: EntryFormProps) {
  const [type, setType] = useState<LedgerCreate['type']>('expense');
  const [content, setContent] = useState('');
  const [amount, setAmount] = useState('');
  const [category, setCategory] = useState('');
  const [date, setDate] = useState(todayDateString());
  const [submitting, setSubmitting] = useState(false);
  const [localError, setLocalError] = useState<string | null>(null);
  const [submitError, setSubmitError] = useState<unknown>(null);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const cents = toCents(amount);
    if (!content.trim()) {
      setLocalError(t('capture.titleRequired'));
      return;
    }
    if (cents === null) {
      setLocalError(t('finance.invalidAmount'));
      return;
    }
    setLocalError(null);
    setSubmitError(null);
    setSubmitting(true);
    try {
      const occurredAt =
        date === todayDateString()
          ? new Date().toISOString()
          : new Date(`${date}T12:00:00`).toISOString();
      const response = await api.createLedgerEntry({
        type,
        content: content.trim(),
        amountCents: cents,
        category: category.trim() ? category.trim() : null,
        occurredAt,
      });
      onSaved(response);
      setContent('');
      setAmount('');
      setCategory('');
    } catch (error) {
      setSubmitError(error);
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <Card title={t('finance.addEntry')}>
      <form className="form" onSubmit={submit}>
        <div className="form-grid">
          <div className="field">
            <label className="field-label" htmlFor="ledger-type">
              {t('finance.form.type')}
            </label>
            <select
              id="ledger-type"
              className="select"
              value={type}
              onChange={(event) => setType(event.target.value as LedgerCreate['type'])}
              disabled={submitting}
            >
              <option value="expense">{t('finance.expense')}</option>
              <option value="income">{t('finance.income')}</option>
            </select>
          </div>

          <div className="field">
            <label className="field-label" htmlFor="ledger-amount">
              {t('finance.form.amount')}
            </label>
            <input
              id="ledger-amount"
              className="input"
              inputMode="decimal"
              value={amount}
              placeholder="0.00"
              onChange={(event) => setAmount(event.target.value)}
              disabled={submitting}
            />
          </div>

          <div className="field form-span-2">
            <label className="field-label" htmlFor="ledger-content">
              {t('finance.form.content')}
            </label>
            <input
              id="ledger-content"
              className="input"
              value={content}
              maxLength={200}
              onChange={(event) => setContent(event.target.value)}
              disabled={submitting}
              required
            />
          </div>

          <div className="field">
            <label className="field-label" htmlFor="ledger-category">
              {t('finance.form.category')}
            </label>
            <input
              id="ledger-category"
              className="input"
              value={category}
              maxLength={30}
              onChange={(event) => setCategory(event.target.value)}
              disabled={submitting}
            />
          </div>

          <div className="field">
            <label className="field-label" htmlFor="ledger-date">
              {t('finance.form.date')}
            </label>
            <input
              id="ledger-date"
              className="input"
              type="date"
              value={date}
              onChange={(event) => setDate(event.target.value)}
              disabled={submitting}
            />
          </div>
        </div>

        {localError ? (
          <div className="banner banner-error" role="alert">
            {localError}
          </div>
        ) : null}
        {submitError ? (
          <div className="banner banner-error" role="alert">
            {errorMessage(submitError)}
          </div>
        ) : null}

        <div className="form-actions">
          <button type="submit" className="btn btn-primary" disabled={submitting || readOnly}>
            {submitting ? t('finance.form.saving') : t('finance.form.save')}
          </button>
        </div>
      </form>
    </Card>
  );
}

interface BalanceFormProps {
  readOnly: boolean;
  current: number | null;
  onSaved: (aggregate: FinanceAggregate, initialBalanceCents: number | null) => void;
}

function BalanceForm({ readOnly, current, onSaved }: BalanceFormProps) {
  const [amount, setAmount] = useState(current === null ? '' : String(current / 100));
  const [submitting, setSubmitting] = useState(false);
  const [localError, setLocalError] = useState<string | null>(null);
  const [submitError, setSubmitError] = useState<unknown>(null);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const cents = toCents(amount);
    if (cents === null) {
      setLocalError(t('finance.invalidAmount'));
      return;
    }
    setLocalError(null);
    setSubmitError(null);
    setSubmitting(true);
    try {
      const response = await api.putFinanceConfig(cents);
      onSaved(response.aggregate, response.initialBalanceCents);
    } catch (error) {
      setSubmitError(error);
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <form className="form" onSubmit={submit}>
      <div className="field">
        <label className="field-label" htmlFor="finance-initial-balance">
          {t('finance.balanceAmount')}
        </label>
        <input
          id="finance-initial-balance"
          className="input"
          inputMode="decimal"
          value={amount}
          placeholder="0.00"
          onChange={(event) => setAmount(event.target.value)}
          disabled={submitting}
        />
      </div>
      {localError ? (
        <div className="banner banner-error" role="alert">
          {localError}
        </div>
      ) : null}
      {submitError ? (
        <div className="banner banner-error" role="alert">
          {errorMessage(submitError)}
        </div>
      ) : null}
      <div className="form-actions">
        <button type="submit" className="btn btn-ghost btn-sm" disabled={submitting || readOnly}>
          {t('finance.saveBalance')}
        </button>
      </div>
    </form>
  );
}

interface BudgetFormProps {
  readOnly: boolean;
  budget: Budget | null;
  onSaved: (budget: Budget, aggregate: FinanceAggregate) => void;
}

function BudgetForm({ readOnly, budget, onSaved }: BudgetFormProps) {
  const fallback = currentMonthRange();
  const [amount, setAmount] = useState(budget ? String(budget.amountCents / 100) : '');
  const [startDate, setStartDate] = useState(budget?.startDate ?? fallback.start);
  const [endDate, setEndDate] = useState(budget?.endDate ?? fallback.end);
  const [submitting, setSubmitting] = useState(false);
  const [localError, setLocalError] = useState<string | null>(null);
  const [submitError, setSubmitError] = useState<unknown>(null);

  useEffect(() => {
    setAmount(budget ? String(budget.amountCents / 100) : '');
    setStartDate(budget?.startDate ?? fallback.start);
    setEndDate(budget?.endDate ?? fallback.end);
  }, [budget, fallback.start, fallback.end]);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    const cents = toCents(amount);
    if (cents === null) {
      setLocalError(t('finance.invalidAmount'));
      return;
    }
    if (!startDate || !endDate || startDate > endDate) {
      setLocalError(t('finance.invalidPeriod'));
      return;
    }
    setLocalError(null);
    setSubmitError(null);
    setSubmitting(true);
    try {
      const response = await api.putBudget({
        amountCents: cents,
        startDate,
        endDate,
        baseVersion: budget?.version ?? null,
      });
      onSaved(
        {
          amountCents: response.amountCents,
          startDate: response.startDate,
          endDate: response.endDate,
          version: response.version,
        },
        response.aggregate,
      );
    } catch (error) {
      setSubmitError(error);
    } finally {
      setSubmitting(false);
    }
  }

  return (
    <form className="form" onSubmit={submit}>
      <div className="form-grid">
        <div className="field">
          <label className="field-label" htmlFor="budget-amount">
            {t('finance.budgetAmount')}
          </label>
          <input
            id="budget-amount"
            className="input"
            inputMode="decimal"
            value={amount}
            placeholder="0.00"
            onChange={(event) => setAmount(event.target.value)}
            disabled={submitting}
          />
        </div>
        <div className="field">
          <label className="field-label" htmlFor="budget-start">
            {t('finance.budgetStart')}
          </label>
          <input
            id="budget-start"
            className="input"
            type="date"
            value={startDate}
            onChange={(event) => setStartDate(event.target.value)}
            disabled={submitting}
          />
        </div>
        <div className="field">
          <label className="field-label" htmlFor="budget-end">
            {t('finance.budgetEnd')}
          </label>
          <input
            id="budget-end"
            className="input"
            type="date"
            value={endDate}
            onChange={(event) => setEndDate(event.target.value)}
            disabled={submitting}
          />
        </div>
      </div>
      {localError ? (
        <div className="banner banner-error" role="alert">
          {localError}
        </div>
      ) : null}
      {submitError ? (
        <div className="banner banner-error" role="alert">
          {errorMessage(submitError)}
        </div>
      ) : null}
      <div className="form-actions">
        <button type="submit" className="btn btn-ghost btn-sm" disabled={submitting || readOnly}>
          {t('finance.saveBudget')}
        </button>
      </div>
    </form>
  );
}

export function FinancePage() {
  const { readOnly } = useHost();
  const loader = useAsync(async () => {
    const [summary, config, budget, ledger] = await Promise.all([
      api.getFinanceSummary(),
      api.getFinanceConfig(),
      api.getBudget(),
      api.listLedger({ limit: 20 }),
    ]);
    return { summary, config, budget, ledger };
  }, []);

  const [summary, setSummary] = useState<FinanceAggregate | null>(null);
  const [budget, setBudget] = useState<Budget | null>(null);
  const [initialBalance, setInitialBalance] = useState<number | null>(null);
  const [ledger, setLedger] = useState<LedgerEntry[]>([]);

  useEffect(() => {
    if (!loader.data) return;
    setSummary(loader.data.summary);
    setBudget(loader.data.budget);
    setInitialBalance(loader.data.config.initialBalanceCents);
    setLedger(loader.data.ledger.items);
  }, [loader.data]);

  const budgetView = summary?.budget ?? null;

  function handleEntrySaved(response: LedgerWriteResponse) {
    setSummary(response.aggregate);
    setLedger((previous) => [response, ...previous]);
  }

  function handleBalanceSaved(aggregate: FinanceAggregate, balanceCents: number | null) {
    setSummary(aggregate);
    setInitialBalance(balanceCents);
  }

  function handleBudgetSaved(nextBudget: Budget, aggregate: FinanceAggregate) {
    setBudget(nextBudget);
    setSummary(aggregate);
  }

  return (
    <div className="page">
      <PageHeader title={t('finance.title')} subtitle={t('finance.subtitle')} />

      {loader.loading && !loader.data ? <LoadingState rows={6} /> : null}

      {loader.error && !loader.data && isModuleDisabledError(loader.error) ? (
        <Card title={t('finance.title')}>
          <ModuleDisabledState module="finance" />
        </Card>
      ) : null}

      {loader.error && !loader.data && !isModuleDisabledError(loader.error) ? (
        <ErrorState error={loader.error} onRetry={loader.reload} />
      ) : null}

      {loader.data ? (
        <>
          <div className="grid grid-2">
            <Card title={t('finance.balance')}>
              <div className="stat-value">
                {summary?.balanceCents === null || summary?.balanceCents === undefined
                  ? t('finance.needsSetup')
                  : formatCents(summary.balanceCents)}
              </div>
              <div className="stat-hint">
                {summary?.needsSetup
                  ? t('finance.needsSetupHint')
                  : `${t('finance.initialBalance')} · ${formatCents(initialBalance)}`}
              </div>
              {!readOnly ? (
                <div style={{ marginTop: 'var(--space-4)' }}>
                  <div className="stat-label">{t('finance.setupBalance')}</div>
                  <div className="stat-hint">{t('finance.setupBalanceHint')}</div>
                  <BalanceForm
                    readOnly={readOnly}
                    current={initialBalance}
                    onSaved={handleBalanceSaved}
                  />
                </div>
              ) : null}
            </Card>

            <Card
              title={t('finance.budget')}
              action={
                budgetView ? (
                  <span className="badge">{budgetStatusLabel(budgetView.status)}</span>
                ) : undefined
              }
            >
              {budget === null ? (
                <EmptyState
                  title={t('finance.budgetNotSet')}
                  description={t('finance.budgetNotSetHint')}
                />
              ) : (
                <>
                  <div className="stat-value">{formatCents(budget.amountCents)}</div>
                  <div className="stat-hint">
                    {t('finance.period')} · {formatDate(budget.startDate)} –{' '}
                    {formatDate(budget.endDate)}
                    {budgetView ? ` · ${budgetStatusLabel(budgetView.status)}` : ''}
                  </div>
                  {budgetView && budgetView.status === 'active' ? (
                    <>
                      <div className="progress">
                        <div
                          className={`progress-fill ${
                            budgetView.spentCents !== null &&
                            budgetView.spentCents !== undefined &&
                            budgetView.spentCents > budget.amountCents
                              ? 'is-over'
                              : ''
                          }`}
                          style={{
                            width: `${percent(budgetView.spentCents ?? 0, budget.amountCents)}%`,
                          }}
                        />
                      </div>
                      <div className="stat-hint">
                        {t('finance.spent')} {formatCents(budgetView.spentCents)} ·{' '}
                        {t('finance.remaining')} {formatCents(budgetView.remainingCents)}
                      </div>
                    </>
                  ) : (
                    <div className="stat-hint">
                      {t('finance.spent')} {formatCents(budgetView?.spentCents)} ·{' '}
                      {t('finance.remaining')} {formatCents(budgetView?.remainingCents)}
                    </div>
                  )}
                </>
              )}

              {!readOnly ? (
                <div style={{ marginTop: 'var(--space-4)' }}>
                  <div className="stat-label">{t('finance.editBudget')}</div>
                  <BudgetForm
                    readOnly={readOnly}
                    budget={budget}
                    onSaved={handleBudgetSaved}
                  />
                </div>
              ) : null}
            </Card>
          </div>

          {!readOnly ? <EntryForm readOnly={readOnly} onSaved={handleEntrySaved} /> : null}

          <Card
            title={t('finance.ledger')}
            subtitle={`${ledger.length} ${t('common.all')}`}
          >
            {ledger.length === 0 ? (
              <EmptyState title={t('finance.empty')} description={t('finance.emptyHint')} />
            ) : (
              <ul className="list">
                {ledger.map((entry) => (
                  <li className="list-row" key={entry.id}>
                    <div className="list-main">
                      <div className="list-title">{entry.content}</div>
                      <div className="list-meta">
                        <span>{formatDateTime(entry.occurredAt)}</span>
                        {entry.category ? <span>{entry.category}</span> : null}
                        {entry.source !== 'web' ? (
                          <span className="badge badge-source">{sourceLabel(entry.source)}</span>
                        ) : null}
                      </div>
                    </div>
                    <div
                      className={`amount ${
                        entry.type === 'income' ? 'amount-income' : 'amount-expense'
                      }`}
                    >
                      {entry.type === 'income' ? '+' : '-'}
                      {formatCents(entry.amountCents)}
                    </div>
                  </li>
                ))}
              </ul>
            )}
          </Card>
        </>
      ) : null}
    </div>
  );
}
