import { useRef, useState, type FormEvent } from 'react';
import { API_MODE } from '../api/client';
import { isApiError } from '../api/errors';
import { useAuth } from '../auth/AuthProvider';
import { t } from '../i18n/messages';
import { errorMessage } from '../utils/errorText';

export function LoginPage() {
  const { login } = useAuth();
  const [password, setPassword] = useState('');
  const [submitting, setSubmitting] = useState(false);
  const [fieldError, setFieldError] = useState<string | null>(null);
  const [serverError, setServerError] = useState<unknown>(null);
  const submittingRef = useRef(false);

  async function submit(event: FormEvent<HTMLFormElement>) {
    event.preventDefault();
    if (submittingRef.current) return;
    if (password.length < 12 || password.length > 128) {
      setFieldError(t('auth.passwordTooShort'));
      setServerError(null);
      return;
    }

    submittingRef.current = true;
    setSubmitting(true);
    setFieldError(null);
    setServerError(null);
    try {
      await login(password);
    } catch (caught) {
      // 密码错误与锁定属于登录结果；就地提示，不清空已输入内容。
      if (isApiError(caught) && caught.code === 'UNAUTHORIZED') {
        setFieldError(t('auth.invalidPassword'));
      } else {
        setServerError(caught);
      }
    } finally {
      submittingRef.current = false;
      setSubmitting(false);
    }
  }

  return (
    <>
      <h1 className="auth-title">{t('auth.login.title')}</h1>
      <p className="auth-subtitle">{t('auth.login.subtitle')}</p>

      <form className="form auth-form" onSubmit={(event) => void submit(event)} noValidate>
        <div className="field">
          <label className="field-label" htmlFor="login-password">
            {t('auth.password')}
          </label>
          <input
            id="login-password"
            className="input"
            type="password"
            autoComplete="current-password"
            minLength={12}
            maxLength={128}
            value={password}
            onChange={(event) => {
              setPassword(event.target.value);
              setFieldError(null);
              setServerError(null);
            }}
            disabled={submitting}
            autoFocus
            aria-invalid={Boolean(fieldError)}
            aria-describedby={fieldError ? 'login-password-error' : undefined}
            required
          />
          {fieldError ? (
            <p className="field-error" id="login-password-error" role="alert">
              {fieldError}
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
          {submitting ? t('auth.login.submitting') : t('auth.login.submit')}
        </button>
      </form>

      <p className="auth-hint">{t('auth.forgotHint')}</p>
    </>
  );
}
