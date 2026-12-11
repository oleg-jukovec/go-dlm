package dlm

import (
	"errors"
	"strings"

	"github.com/tarantool/go-tarantool/v3"
)

// Error mirrors one error kind of the dlm server: the kind's name
// under the DLM_ prefix and its wire code, the pair dlm/errors.lua
// publishes. A server answer of a published kind surfaces from a
// Future as an Error carrying that kind and the server's message;
// match answers with errors.Is against the Err* values below. The
// pair identifies the kind; the message is for humans and is never
// matched.
type Error struct {
	// Type is the kind's name: "DLM_IN_USE", "DLM_STALE_TOKEN", ...
	Type string
	// Code is the kind's wire code: 0x444C4D — 'DLM' in ASCII — plus
	// the kind's ordinal.
	Code uint64
	// Msg is the server's human-readable reason, empty on the kind
	// values themselves.
	Msg string

	// wrapped is the connector's server error the answer arrived in.
	wrapped error
}

// The six kinds the dlm server raises, one to one with
// dlm/errors.lua: the DLM_-prefixed name and the code 0x444C4D plus
// the kind's ordinal, the pair the server publishes and never
// renumbers. A kind added on the server is a spec update here; until
// then a newer server's kinds pass through as the connector's own
// error.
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
)

var kinds = []*Error{
	ErrIllegalParams,
	ErrInUse,
	ErrNotFound,
	ErrStaleToken,
	ErrNotInitialized,
	ErrReadOnly,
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

// mirrorError turns a server answer of a published kind into the
// kind's Go error value, wrapping the connector's server error; the
// whole pair — the type name and the code — decides, the message
// never does. Everything that is not a published kind passes through
// unchanged: the client never mints a kind of its own.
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
