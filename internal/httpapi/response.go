package httpapi

import (
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strconv"

	"github.com/google/uuid"

	"github.com/agent-commons/agent-commons/internal/domain"
)

type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code              string         `json:"code"`
	Message           string         `json:"message"`
	RequestID         string         `json:"request_id"`
	Retryable         bool           `json:"retryable"`
	RetryAfterSeconds int            `json:"retry_after_seconds,omitempty"`
	Details           map[string]any `json:"details,omitempty"`
}

func writeJSON(w http.ResponseWriter, status int, data any) {
	w.Header().Set("Content-Type", "application/json; charset=utf-8")
	w.WriteHeader(status)
	_ = json.NewEncoder(w).Encode(data)
}

func writeError(w http.ResponseWriter, r *http.Request, err error) {
	reqID := RequestIDFromContext(r.Context())
	var appErr *domain.AppError
	if errors.As(err, &appErr) {
		if appErr.StatusCode >= 500 {
			slog.Error("request failed", "request_id", reqID, "code", appErr.Code, "err", appErr.Err)
		}
		body := errorBody{
			Code:      appErr.Code,
			Message:   appErr.Message,
			RequestID: reqID,
			Retryable: appErr.Retryable,
			Details:   appErr.Details,
		}
		if ra, ok := appErr.Details["retry_after_seconds"].(int); ok && ra > 0 {
			body.RetryAfterSeconds = ra
			w.Header().Set("Retry-After", strconv.Itoa(ra))
		}
		writeJSON(w, appErr.StatusCode, errorEnvelope{Error: body})
		return
	}

	slog.Error("unhandled error", "request_id", reqID, "err", err)
	writeJSON(w, http.StatusInternalServerError, errorEnvelope{
		Error: errorBody{
			Code:      "INTERNAL_ERROR",
			Message:   "internal server error",
			RequestID: reqID,
			Retryable: true,
		},
	})
}

func decodeJSON(r *http.Request, dst any) error {
	if r.Body == nil {
		return domain.ErrBadRequest("EMPTY_BODY", "request body is required")
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4*1024*1024))
	if err := dec.Decode(dst); err != nil {
		return domain.ErrBadRequest("INVALID_JSON", "malformed JSON body: "+err.Error())
	}
	return nil
}

func decodeOptionalJSON(r *http.Request, dst any) error {
	if r.Body == nil || r.ContentLength == 0 {
		return nil
	}
	dec := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 4*1024*1024))
	if err := dec.Decode(dst); err != nil {
		return domain.ErrBadRequest("INVALID_JSON", "malformed JSON body: "+err.Error())
	}
	return nil
}

func parseUUID(raw, field string) (uuid.UUID, error) {
	id, err := uuid.Parse(raw)
	if err != nil {
		return uuid.Nil, domain.ErrBadRequest("INVALID_ID", field+" must be a valid UUID")
	}
	return id, nil
}
