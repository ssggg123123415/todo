import { useMemo, useRef, useState, type FormEvent } from 'react';
import { API_MODE } from '../api/client';
import { useAuth } from '../auth/AuthProvider';
import { t } from '../i18n/messages';
import { errorMessage } from '../utils/errorText';

const FALLBACK_TIMEZONES = [
  'Asia/Shanghai',
  'Asia/Tokyo',
  'Asia/Singapore',
  'Europe/London',
  'Europe/Berlin',
  'America/New_York',
  'America/Los_Angeles',
  'UTC',
];

function timezoneOptions(): string[] {
  const intl = Intl as unknown as { supportedValuesOf?: (key: string) => string[] };
  const supported = intl.supportedValuesOf?.('timeZone');
  return supported && supported.length > 0 ? supported : FALLBACK_TIMEZONES;
}

function deviceTimezone(): string {
  return Intl.DateTimeFormat().resolvedOptions().timeZone || 'Asia/Shanghai';
}

function isValidTimezone(timezone: string): boolean {
  if (!timezone) return false;
  try {
    new Intl.DateTimeFormat('en-US', { timeZone: timezone });
    return true;
  } catch {
    return false;
  }
}

interface SetupErrors {
  password?: string;
  confirmPassword?: string;
  timezone?: string;
}

export function SetupPage() {
  const { setup } = useAuth();
  const zones = useMemo(timezoneOptions, []);
  const [password, setPassword] = useState('');
  const [confirmPassword, setConfirmPassword] = useState('');
  const [timezone, setTimezone] = useState(deviceTimezone);
  const [submitting, setSubmitting] = useState(false);
  const [errors, setErrors] = useState<SetupErrors>({});
  const [serverError, setServerError] = useState<unknown>(null);
  const submittingRef = useRef(false);

  function clearError(field: keyof SetupErrors) {
    setErrors((previous) => {
      if (!previous[field]) return previous;
      const next = { ...previous };
      delete next[field];
      return next;
    });
    setServerError(null);
  }

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (submittingRef.current) return;

    const nextErrors: SetupErrors = {};
    if (password.length < 12 || password.length > 128) {
      nextErrors.password = t('auth.passwordTooShort');
    }
    if (password !== confirmPassword) {
      nextErrors.confirmPassword = t('auth.passwordMismatch');
    }
    if (!isValidTimezone(timezone.trim())) {
      nextErrors.timezone = t('auth.timezoneInvalid');
    }
    if (Object.keys(nextErrors).length > 0) {
      setErrors(nextErrors);
      setServerError(null);
      return;
    }

    submittingRef.current = true;
    setSubmitting(true);
    setErrors({});
    setServerError(null);
    try {
      await setup({
        password,
        confirmPassword,
        timezone: timezone.trim(),
      });
    } catch (caught) {
      setServerError(caught);
    } finally {
      submittingRef.current = false;
      setSubmitting(false);
    }
  }

  return (
    <>
      <h1 className="auth-title">{t('auth.setup.title')}</h1>
      <p className="auth-subtitle">{t('auth.setup.subtitle')}</p>

      <form className="form auth-form" onSubmit={(event) => void submit(event)} noValidate>
        <div className="field">
          <label className="field-label" htmlFor="setup-password">
            {t('auth.password')}
          </label>
          <input
            id="setup-password"
            className="input"
            type="password"
            autoComplete="new-password"
            minLength={12}
            maxLength={128}
            value={password}
            onChange={(event) => {
              setPassword(event.target.value);
              clearError('password');
            }}
            disabled={submitting}
            aria-invalid={Boolean(errors.password)}
            aria-describedby={errors.password ? 'setup-password-error' : undefined}
            required
          />
          {errors.password ? (
            <p className="field-error" id="setup-password-error" role="alert">
              {errors.password}
            </p>
          ) : (
            <span className="settings-hint">{t('auth.passwordRule')}</span>
          )}
        </div>

        <div className="field">
          <label className="field-label" htmlFor="setup-confirm">
            {t('auth.confirmPassword')}
          </label>
          <input
            id="setup-confirm"
            className="input"
            type="password"
            autoComplete="new-password"
            minLength={12}
            maxLength={128}
            value={confirmPassword}
            onChange={(event) => {
              setConfirmPassword(event.target.value);
              clearError('confirmPassword');
            }}
            disabled={submitting}
            aria-invalid={Boolean(errors.confirmPassword)}
            aria-describedby={errors.confirmPassword ? 'setup-confirm-error' : undefined}
            required
          />
          {errors.confirmPassword ? (
            <p className="field-error" id="setup-confirm-error" role="alert">
              {errors.confirmPassword}
            </p>
          ) : null}
        </div>

        <div className="field">
          <label className="field-label" htmlFor="setup-timezone">
            {t('auth.timezone')}
          </label>
          <input
            id="setup-timezone"
            className="input"
            list="timezone-options"
            value={timezone}
            onChange={(event) => {
              setTimezone(event.target.value);
              clearError('timezone');
            }}
            disabled={submitting}
            aria-invalid={Boolean(errors.timezone)}
            aria-describedby={errors.timezone ? 'setup-timezone-error' : undefined}
            required
          />
          <datalist id="timezone-options">
            {zones.map((zone) => (
              <option key={zone} value={zone} />
            ))}
          </datalist>
          {errors.timezone ? (
            <p className="field-error" id="setup-timezone-error" role="alert">
              {errors.timezone}
            </p>
          ) : null}
        </div>

        {serverError ? (
          <div className="banner banner-error" role="alert">
            {errorMessage(serverError)}
          </div>
        ) : null}

        {API_MODE === 'mock' ? <p className="auth-hint">{t('auth.mockHint')}</p> : null}

        <button type="submit" className="btn btn-primary" disabled={submitting}>
          {submitting ? t('auth.setup.submitting') : t('auth.setup.submit')}
        </button>
      </form>
    </>
  );
}
