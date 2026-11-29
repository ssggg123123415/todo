package api

import (
	"encoding/json"
	"errors"
	"mime"
	"net/http"
)

// decodeJSON 按契约在 HTTP 层拒绝缺 Content-Type、非 JSON、超限与畸形请求体。
func decodeJSON(w http.ResponseWriter, r *http.Request, dst any, maxBytes int64) *apiError {
	mediaType, _, err := mime.ParseMediaType(r.Header.Get("Content-Type"))
	if err != nil || mediaType != "application/json" {
		return badRequest("Content-Type must be application/json")
	}
	r.Body = http.MaxBytesReader(w, r.Body, maxBytes)
	if err := json.NewDecoder(r.Body).Decode(dst); err != nil {
		var maxBytesErr *http.MaxBytesError
		if errors.As(err, &maxBytesErr) {
			return badRequest("request body too large")
		}
		return badRequest("malformed JSON body")
	}
	return nil
}
