package agentcontext

import (
	"errors"

	v1 "github.com/ArtisanCloud/PowerXPlugin/framework/backend/go/runtime/agentcontext/contract"
)

type Reason string

func (r Reason) Error() string { return string(r) }

const (
	InvalidRequest      Reason = "INVALID_REQUEST"
	Unauthenticated     Reason = "UNAUTHENTICATED"
	Forbidden           Reason = "FORBIDDEN"
	NotFound            Reason = "NOT_FOUND"
	VersionConflict     Reason = "VERSION_CONFLICT"
	IdempotencyConflict Reason = "IDEMPOTENCY_CONFLICT"
	BindingConflict     Reason = "BINDING_CONFLICT"
	Archived            Reason = "PROJECT_ARCHIVED"
	DefinitionChanged   Reason = "DEFINITION_CHANGED"
	InvalidState        Reason = "INVALID_STATE"
	Expired             Reason = "CHANGE_EXPIRED"
	EvidenceStale       Reason = "EVIDENCE_STALE"
	ImpactChanged       Reason = "IMPACT_CHANGED"
	InvalidValue        Reason = "INVALID_VALUE"
	PolicyDenied        Reason = "POLICY_DENIED"
	ReviewRequired      Reason = "REVIEW_REQUIRED"
	SlotLocked          Reason = "SLOT_LOCKED"
	Unsupported         Reason = "UNSUPPORTED_CONTRACT"
	Unavailable         Reason = "AUTHORITY_UNAVAILABLE"
)

var codes = map[Reason]int{
	InvalidRequest: 400, Unauthenticated: 401, Forbidden: 403, NotFound: 404,
	VersionConflict: 409, IdempotencyConflict: 409, BindingConflict: 409, Archived: 409,
	DefinitionChanged: 409, InvalidState: 409, Expired: 410, EvidenceStale: 412, ImpactChanged: 412,
	InvalidValue: 422, PolicyDenied: 422, ReviewRequired: 422, SlotLocked: 423, Unsupported: 426, Unavailable: 503,
}

type Conflict struct {
	Reason   Reason
	Revision int64
	Version  int64
}

func (e *Conflict) Error() string { return e.Reason.Error() }
func (e *Conflict) Unwrap() error { return e.Reason }
func ReasonOf(err error) Reason {
	var r Reason
	if errors.As(err, &r) && codes[r] != 0 {
		return r
	}
	var failure *v1.Failure
	if errors.As(err, &failure) && codes[Reason(failure.Data.Reason)] == failure.Code {
		return Reason(failure.Data.Reason)
	}
	if errors.Is(err, v1.ErrInvalid) {
		return InvalidRequest
	}
	return Unavailable
}

// Failure accepts a locale renderer rather than forwarding error strings.
func Failure(err error, trace string, translate func(Reason) string) (v1.Failure, error) {
	if err == nil || translate == nil {
		return v1.Failure{}, InvalidRequest
	}
	r := ReasonOf(err)
	f := v1.Failure{Code: codes[r], Message: translate(r), Data: v1.ErrorData{Reason: string(r), TraceID: trace}}
	var c *Conflict
	if errors.As(err, &c) {
		f.Data.CurrentRevision = &c.Revision
		if c.Version > 0 {
			f.Data.CurrentVersion = &c.Version
		}
	}
	if v1.Validate("error", f) != nil {
		return v1.Failure{}, InvalidRequest
	}
	return f, nil
}
