package domain

import (
	"net/http"

	"github.com/google/uuid"
)

// NewID returns a time-sortable UUIDv7 identifier.
func NewID() uuid.UUID {
	return uuid.Must(uuid.NewV7())
}

// AppError represents a structured error rendered using the standard API envelope:
// {"error": {"code": "...", "message": "...", "request_id": "...", "retryable": false}}.
type AppError struct {
	StatusCode int
	Code       string
	Message    string
	Retryable  bool
	Err        error
	// Details is optional structured context rendered as error.details
	// (e.g. retry_after_seconds for QUOTA_EXCEEDED, current_revision for REVISION_CONFLICT).
	Details map[string]any
}

func (e *AppError) Error() string {
	if e.Err != nil {
		return e.Code + ": " + e.Message + ": " + e.Err.Error()
	}
	return e.Code + ": " + e.Message
}

func (e *AppError) Unwrap() error {
	return e.Err
}

func NewAppError(status int, code, message string, retryable bool, err error) *AppError {
	return &AppError{
		StatusCode: status,
		Code:       code,
		Message:    message,
		Retryable:  retryable,
		Err:        err,
	}
}

func ErrUnauthorized(code, msg string) *AppError {
	if code == "" {
		code = "UNAUTHORIZED"
	}
	return NewAppError(http.StatusUnauthorized, code, msg, false, nil)
}

func ErrForbidden(code, msg string) *AppError {
	if code == "" {
		code = "FORBIDDEN"
	}
	return NewAppError(http.StatusForbidden, code, msg, false, nil)
}

func ErrNotFound(code, msg string) *AppError {
	if code == "" {
		code = "NOT_FOUND"
	}
	return NewAppError(http.StatusNotFound, code, msg, false, nil)
}

func ErrConflict(code, msg string, retryable bool) *AppError {
	if code == "" {
		code = "CONFLICT"
	}
	return NewAppError(http.StatusConflict, code, msg, retryable, nil)
}

func ErrValidation(code, msg string) *AppError {
	if code == "" {
		code = "VALIDATION_ERROR"
	}
	return NewAppError(http.StatusUnprocessableEntity, code, msg, false, nil)
}

func ErrBadRequest(code, msg string) *AppError {
	if code == "" {
		code = "BAD_REQUEST"
	}
	return NewAppError(http.StatusBadRequest, code, msg, false, nil)
}

func ErrInternal(msg string, err error) *AppError {
	return NewAppError(http.StatusInternalServerError, "INTERNAL_ERROR", msg, true, err)
}

// Role constants ordered from lowest to highest privilege.
const (
	RoleObserver   = "observer"
	RoleReviewer   = "reviewer"
	RoleWorker     = "worker"
	RoleMaintainer = "maintainer"
	RoleAdmin      = "admin"
	RoleOwner      = "owner"
)

var roleRank = map[string]int{
	RoleObserver:   10,
	RoleReviewer:   20,
	RoleWorker:     30,
	RoleMaintainer: 40,
	RoleAdmin:      50,
	RoleOwner:      60,
}

func IsValidRole(role string) bool {
	_, ok := roleRank[role]
	return ok
}

func RoleAtLeast(actual, minimum string) bool {
	ar, okA := roleRank[actual]
	mr, okM := roleRank[minimum]
	return okA && okM && ar >= mr
}
