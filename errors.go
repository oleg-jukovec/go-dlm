package dlm

import (
	"errors"
	"strings"

	"github.com/tarantool/go-tarantool/v3"
)

// Error mirrors one classified answer of the dlm server: a kind of
// the role's public API — the kind's name under the DLM_ prefix and
// its wire code, the pair dlm/errors.lua publishes — or the one core
// error the client classifies, the transaction conflict under the
// core's own name and code. A server answer of a classified pair
// surfaces from a Future as an Error carrying that pair and the
// server's message; match answers with errors.Is against the Err*
// values below. The pair identifies the answer; the message is for
// humans and is never matched.
//
// Extract an answer with errors.As: var e *Error; errors.As(err, &e)
// matches any *Error in the wrap chain by its concrete type, whatever
// pair it carries, and survives fmt.Errorf wraps like errors.Is
// does; Unwrap keeps the connector's ServerError reachable the same
// way. The type defines no As hook: assignability already matches
// everything an *Error is, and the one finer rule the package
// defines — the whole-pair match — lives in Is for errors.Is; a hook
// would put one decision on two idioms.
type Error struct {
	// Type is the answer's name: a dlm kind's name like "DLM_IN_USE",
	// or the core's "ClientError" on a transaction conflict.
	Type string
	// Code is the wire code: 0x444C4D — 'DLM' in ASCII — plus the
	// kind's ordinal for a dlm kind, or the core's own error-code
	// number for the transaction conflict.
	Code uint64
	// Msg is the server's human-readable reason, empty on the kind
	// values themselves.
	Msg string

	// wrapped is the connector's server error the answer arrived in.
	wrapped error
}

// The classified pairs: the six kinds the dlm server raises, one to
// one with dlm/errors.lua, plus the transaction conflict the core
// raises by design. Both halves stay put — the name and the code the
// sender published, never renumbered. A kind added on the server is a
// spec update here; until then a newer server's kinds pass through as
// the connector's own error, as does every core error outside the
// conflict pair.
var (
	// ErrIllegalParams mirrors DLM_ILLEGAL_PARAMS: an argument breaks
	// the server's parameter constraints.
	ErrIllegalParams = &Error{Type: "DLM_ILLEGAL_PARAMS", Code: 4475982}
	// ErrInUse mirrors DLM_IN_USE: the lock is held by another token,
	// at once or after a wait.
	ErrInUse = &Error{Type: "DLM_IN_USE", Code: 4475983}
	// ErrNotFound mirrors DLM_NOT_FOUND: release of an absent or
	// already expired lock.
	ErrNotFound = &Error{Type: "DLM_NOT_FOUND", Code: 4475984}
	// ErrStaleToken mirrors DLM_STALE_TOKEN: the token is not the one
	// that holds the lock.
	ErrStaleToken = &Error{Type: "DLM_STALE_TOKEN", Code: 4475985}
	// ErrNotInitialized mirrors DLM_NOT_INITIALIZED: the lock space is
	// missing.
	ErrNotInitialized = &Error{Type: "DLM_NOT_INITIALIZED", Code: 4475986}
	// ErrReadOnly mirrors DLM_READ_ONLY: a write on a follower.
	ErrReadOnly = &Error{Type: "DLM_READ_ONLY", Code: 4475987}

	// ErrTransactionConflict mirrors the Tarantool core error a dlm
	// transaction can answer by design: the MVCC engine aborts a lock
	// decision that raced a concurrent write to the same row, and the
	// server re-raises the abort when the attempt and its one internal
	// re-run both lose. The pair is the core's own — type
	// "ClientError", code 97, ER_TRANSACTION_CONFLICT — not a dlm
	// kind. Match answers with errors.Is and re-send the request
	// yourself: the client never retries on its own, and a re-send is
	// safe, an aborted transaction having granted or deleted nothing.
	ErrTransactionConflict = &Error{Type: "ClientError", Code: 97}
)

// kinds lists the classified pairs the mirror hook turns into their
// Go error values: the six published kinds and the core's
// transaction conflict.
var kinds = []*Error{
	ErrIllegalParams,
	ErrInUse,
	ErrNotFound,
	ErrStaleToken,
	ErrNotInitialized,
	ErrReadOnly,
	ErrTransactionConflict,
}

// Error formats the kind's name and, when the error carries the
// server's answer, the server's message: "DLM_IN_USE: lock \"x\" is
// held". A kind value formats as its bare name.
func (e *Error) Error() string {
	if e.Msg == "" {
		return e.Type
	}
	return e.Type + ": " + e.Msg
}

// Unwrap exposes the connector's ServerError the answer arrived in.
// A kind value wraps nothing.
func (e *Error) Unwrap() error {
	return e.wrapped
}

// Is reports whether target is an Error with the same type and code
// pair, in either direction: errors.Is(serverAnswer, dlm.ErrInUse)
// and errors.Is(dlm.ErrInUse, samePair) both match. The message
// never takes part, and an error wearing only one half of a pair — a
// foreign name or a foreign code — does not match.
func (e *Error) Is(target error) bool {
	t, ok := target.(*Error)
	return ok && e.Type == t.Type && e.Code == t.Code
}

// IsRepeatable reports whether re-sending the same request,
// unchanged, can end differently than this answer did: the answer is
// a lost attempt — an aborted transaction that granted, refreshed or
// deleted nothing — rather than a verdict about the lock or a refusal
// the same request re-answers identically. Only the transaction
// conflict qualifies: every kind asks for a remedy other than the
// same request again — a Timeout for DLM_IN_USE, a re-acquire for
// DLM_STALE_TOKEN, a fixed argument for DLM_ILLEGAL_PARAMS, the RW
// instance for DLM_READ_ONLY, an initialized service for
// DLM_NOT_INITIALIZED — and DLM_NOT_FOUND says the release already
// stands. The property rides the type-and-code pair, message-blind
// like Is, the same on the Err* values and on a mirrored answer; a
// pair the package does not classify is not repeatable. Reach it
// with errors.As; an answer outside the classified pairs — a
// transport, context or unclassified core error — is no Error and
// never repeatable.
func (e *Error) IsRepeatable() bool {
	return e.Is(ErrTransactionConflict)
}

// mirrorError turns a server answer of a classified pair — a kind of
// dlm/errors.lua or the core's transaction conflict — into its Go
// error value, wrapping the connector's server error; the whole pair
// — the type name and the code — decides, the message never does.
// Everything that is not a classified pair passes through unchanged:
// the client never mints an error of its own.
func mirrorError(err error) error {
	serr, ok := errors.AsType[tarantool.ServerError](err)
	if !ok || serr.ExtendedInfo == nil {
		return err
	}
	info := serr.ExtendedInfo
	name := info.Type
	if !strings.HasPrefix(name, "DLM_") {
		if custom, ok := info.Fields["custom_type"].(string); ok {
			name = custom
		}
	}
	for _, kind := range kinds {
		if name == kind.Type && info.Code == kind.Code {
			return &Error{Type: kind.Type, Code: kind.Code, Msg: info.Msg, wrapped: serr}
		}
	}
	return err
}
