package api

import (
	"bytes"
	"context"
	"net/http"
	"strings"
	"unicode/utf8"
)

type bufferedResponse struct {
	header http.Header
	status int
	body   bytes.Buffer
}

func (b *bufferedResponse) Header() http.Header { return b.header }

func (b *bufferedResponse) WriteHeader(status int) {
	if b.status == 0 {
		b.status = status
	}
}

func (b *bufferedResponse) Write(p []byte) (int, error) {
	if b.status == 0 {
		b.status = http.StatusOK
	}
	return b.body.Write(p)
}

// idempotent 实现 Idempotency-Key：首请求执行并保存响应，重放直接返回首次结果。
func (s *Server) idempotent(scope string, fn handlerFunc) handlerFunc {
	return func(w http.ResponseWriter, r *http.Request) error {
		key := strings.TrimSpace(r.Header.Get("Idempotency-Key"))
		if key == "" {
			return fn(w, r)
		}
		if length := utf8.RuneCountInString(key); length < 1 || length > 128 {
			return validationError("Idempotency-Key", "Idempotency-Key must be 1-128 characters")
		}

		claimed, existing, err := s.store.ClaimIdempotency(r.Context(), scope, key, s.now())
		if err != nil {
			return s.internal(err)
		}
		if !claimed {
			w.Header().Set("Content-Type", "application/json; charset=utf-8")
			w.WriteHeader(existing.Status)
			_, _ = w.Write(existing.Body)
			return nil
		}

		recorder := &bufferedResponse{header: make(http.Header)}
		finished := false
		defer func() {
			if !finished {
				_ = s.store.AbortIdempotency(context.Background(), scope, key)
			}
		}()

		if err := fn(recorder, r); err != nil {
			return err
		}
		status := recorder.status
		if status == 0 {
			status = http.StatusOK
		}
		if err := s.store.FinishIdempotency(r.Context(), scope, key, status, recorder.body.Bytes()); err != nil {
			s.logger.Warn("store idempotent response failed", "err", err, "scope", scope)
		}
		finished = true

		for name, values := range recorder.header {
			w.Header()[name] = values
		}
		w.WriteHeader(status)
		_, _ = w.Write(recorder.body.Bytes())
		return nil
	}
}
