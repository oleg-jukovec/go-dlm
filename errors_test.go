package dlm_test

import (
	"bytes"
	"encoding/hex"
	"errors"
	"fmt"
	"maps"
	"slices"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tarantool/go-iproto"
	"github.com/tarantool/go-tarantool/v3"
	"github.com/vmihailenco/msgpack/v5"

	"github.com/oleg-jukovec/go-dlm"
)

// headerErrCode is the lossy header code a dlm answer carries on the
// wire; the classification never reads it.
const headerErrCode = iproto.Error(19535)

// allKinds lists the classified values — the six published kinds and
// the transaction conflict — for the no-other-kind checks.
var allKinds = []*dlm.Error{
	dlm.ErrIllegalParams,
	dlm.ErrInUse,
	dlm.ErrNotFound,
	dlm.ErrStaleToken,
	dlm.ErrNotInitialized,
	dlm.ErrReadOnly,
	dlm.ErrTransactionConflict,
}

// errorBody renders an IPROTO response body: the legacy error string
// that makes the connector build a ServerError and, when stack is
// not nil, the extended error stack it decodes into ExtendedInfo.
func errorBody(t *testing.T, legacy string, stack *tarantool.BoxError) []byte {
	t.Helper()
	var buf bytes.Buffer
	enc := msgpack.NewEncoder(&buf)
	encode := func(err error) {
		t.Helper()
		require.NoError(t, err, "encode the error body")
	}
	bodyLen := 1
	if stack != nil {
		bodyLen = 2
	}
	encode(enc.EncodeMapLen(bodyLen))
	encode(enc.EncodeUint(uint64(iproto.IPROTO_ERROR_24)))
	encode(enc.EncodeString(legacy))
	if stack == nil {
		return buf.Bytes()
	}
	// The extended stack: a one-entry map keyed by the MP_ERROR_STACK
	// tag (0x00), an array of one error entry carrying its type
	// (0x00), message (0x03), code (0x05) and fields (0x06).
	encode(enc.EncodeUint(uint64(iproto.IPROTO_ERROR)))
	encode(enc.EncodeMapLen(1))
	encode(enc.EncodeUint(0x00))
	encode(enc.EncodeArrayLen(1))
	entryLen := 3
	if len(stack.Fields) > 0 {
		entryLen++
	}
	encode(enc.EncodeMapLen(entryLen))
	encode(enc.EncodeUint(0x00))
	encode(enc.EncodeString(stack.Type))
	encode(enc.EncodeUint(0x03))
	encode(enc.EncodeString(stack.Msg))
	encode(enc.EncodeUint(0x05))
	encode(enc.EncodeUint(stack.Code))
	if len(stack.Fields) > 0 {
		encode(enc.EncodeUint(0x06))
		encode(enc.EncodeMapLen(len(stack.Fields)))
		for _, key := range slices.Sorted(maps.Keys(stack.Fields)) {
			encode(enc.EncodeString(key))
			encode(enc.Encode(stack.Fields[key]))
		}
	}
	return buf.Bytes()
}

// hexBody decodes a hex fixture of a response body.
func hexBody(t *testing.T, data string) []byte {
	t.Helper()
	body, err := hex.DecodeString(data)
	require.NoError(t, err, "bad fixture hex")
	return body
}

// hookResponse drives an answer body through the request's Response
// factory — the hook that mirrors server kinds at decode time.
func hookResponse(t *testing.T, req tarantool.Request, body []byte) tarantool.Response {
	t.Helper()
	resp, err := req.Response(tarantool.Header{Error: headerErrCode}, bytes.NewReader(body))
	require.NoError(t, err, "Response failed")
	return resp
}

// assertMirroredAnswer drives a server answer of the given shape
// through the acquire hook and checks the mirrored verdict: the kind
// matches and no other, the pair and the stack message are carried,
// the connector's server error stays in the chain.
func assertMirroredAnswer(t *testing.T, legacy string, stack *tarantool.BoxError, kind *dlm.Error) {
	t.Helper()
	resp := hookResponse(t, dlm.NewAcquire("report-builder", 60), errorBody(t, legacy, stack))
	var res dlm.AcquireResult
	got := resp.DecodeTyped(&res)
	require.Error(t, got, "DecodeTyped succeeded on an error answer, want the mirrored kind")
	require.ErrorIs(t, got, kind, "want the mirrored kind")
	for _, other := range allKinds {
		if other == kind {
			continue
		}
		require.NotErrorIs(t, got, other, "want no other kind")
	}
	var mirrored *dlm.Error
	require.ErrorAs(t, got, &mirrored, "want a mirrored dlm.Error")
	require.Equal(t, kind.Type, mirrored.Type, "want the kind's type")
	require.Equal(t, kind.Code, mirrored.Code, "want the kind's code")
	require.Equal(t, stack.Msg, mirrored.Msg, "want the stack message")
	want := kind.Type
	if stack.Msg != "" {
		want += ": " + stack.Msg
	}
	require.Equal(t, want, mirrored.Error(), "want the kind's Error() text")
	var unwrapped tarantool.ServerError
	require.ErrorAs(t, mirrored.Unwrap(), &unwrapped, "want the connector's server error")
	require.NotNil(t, unwrapped.ExtendedInfo, "want the extended info")
	require.Equal(t, stack.Type, unwrapped.ExtendedInfo.Type, "want the stack's type")
	_, ok := errors.AsType[tarantool.ServerError](got)
	require.True(t, ok, "the error keeps the connector's server error in the chain")
}

// assertNoKind checks that an error classifies as no dlm kind: the
// client mints kinds only from published server answers.
func assertNoKind(t *testing.T, err error) {
	t.Helper()
	for _, kind := range allKinds {
		require.NotErrorIs(t, err, kind, "want no dlm kind")
	}
	_, ok := errors.AsType[*dlm.Error](err)
	require.False(t, ok, "the error carries a mirrored dlm.Error, want none")
}

func TestKindsTable(t *testing.T) {
	t.Parallel()

	cases := []struct {
		kind *dlm.Error
		typ  string
		code uint64
	}{
		{dlm.ErrIllegalParams, "DLM_ILLEGAL_PARAMS", 4475982},
		{dlm.ErrInUse, "DLM_IN_USE", 4475983},
		{dlm.ErrNotFound, "DLM_NOT_FOUND", 4475984},
		{dlm.ErrStaleToken, "DLM_STALE_TOKEN", 4475985},
		{dlm.ErrNotInitialized, "DLM_NOT_INITIALIZED", 4475986},
		{dlm.ErrReadOnly, "DLM_READ_ONLY", 4475987},
		{dlm.ErrTransactionConflict, "ClientError", 97},
	}
	for _, tc := range cases {
		t.Run(tc.typ, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.typ, tc.kind.Type, "want the kind's type")
			require.Equal(t, tc.code, tc.kind.Code, "want the kind's code")
			require.Empty(t, tc.kind.Msg, "want no kind message")
			require.NoError(t, tc.kind.Unwrap(), "want no wrapped error")
			require.Equal(t, tc.typ, tc.kind.Error(), "want the bare name")
		})
	}
}

func TestMirrorKindPairs(t *testing.T) {
	t.Parallel()

	msg := "the server's reason"
	cases := []struct {
		name   string
		legacy string
		stack  *tarantool.BoxError
		kind   *dlm.Error
	}{
		{"direct illegal params", msg, &tarantool.BoxError{Type: "DLM_ILLEGAL_PARAMS", Code: 4475982, Msg: msg}, dlm.ErrIllegalParams},
		{"wrapped illegal params", msg, &tarantool.BoxError{Type: "CustomError", Code: 4475982, Msg: msg, Fields: map[string]any{"custom_type": "DLM_ILLEGAL_PARAMS"}}, dlm.ErrIllegalParams},
		{"direct in use", msg, &tarantool.BoxError{Type: "DLM_IN_USE", Code: 4475983, Msg: msg}, dlm.ErrInUse},
		{"wrapped in use", msg, &tarantool.BoxError{Type: "CustomError", Code: 4475983, Msg: msg, Fields: map[string]any{"custom_type": "DLM_IN_USE"}}, dlm.ErrInUse},
		{"direct not found", msg, &tarantool.BoxError{Type: "DLM_NOT_FOUND", Code: 4475984, Msg: msg}, dlm.ErrNotFound},
		{"wrapped not found", msg, &tarantool.BoxError{Type: "CustomError", Code: 4475984, Msg: msg, Fields: map[string]any{"custom_type": "DLM_NOT_FOUND"}}, dlm.ErrNotFound},
		{"direct stale token", msg, &tarantool.BoxError{Type: "DLM_STALE_TOKEN", Code: 4475985, Msg: msg}, dlm.ErrStaleToken},
		{"wrapped stale token", msg, &tarantool.BoxError{Type: "CustomError", Code: 4475985, Msg: msg, Fields: map[string]any{"custom_type": "DLM_STALE_TOKEN"}}, dlm.ErrStaleToken},
		{"direct not initialized", msg, &tarantool.BoxError{Type: "DLM_NOT_INITIALIZED", Code: 4475986, Msg: msg}, dlm.ErrNotInitialized},
		{"wrapped not initialized", msg, &tarantool.BoxError{Type: "CustomError", Code: 4475986, Msg: msg, Fields: map[string]any{"custom_type": "DLM_NOT_INITIALIZED"}}, dlm.ErrNotInitialized},
		{"direct read only", msg, &tarantool.BoxError{Type: "DLM_READ_ONLY", Code: 4475987, Msg: msg}, dlm.ErrReadOnly},
		{"wrapped read only", msg, &tarantool.BoxError{Type: "CustomError", Code: 4475987, Msg: msg, Fields: map[string]any{"custom_type": "DLM_READ_ONLY"}}, dlm.ErrReadOnly},
		{"direct transaction conflict", msg, &tarantool.BoxError{Type: "ClientError", Code: 97, Msg: msg}, dlm.ErrTransactionConflict},
		{"wrapped transaction conflict", msg, &tarantool.BoxError{Type: "CustomError", Code: 97, Msg: msg, Fields: map[string]any{"custom_type": "ClientError"}}, dlm.ErrTransactionConflict},
		{"wrapped with extra fields", msg, &tarantool.BoxError{Type: "CustomError", Code: 4475985, Msg: msg, Fields: map[string]any{"custom_type": "DLM_STALE_TOKEN", "extra": "field"}}, dlm.ErrStaleToken},
		{"message comes from the stack", "legacy text", &tarantool.BoxError{Type: "DLM_IN_USE", Code: 4475983, Msg: msg}, dlm.ErrInUse},
		{"empty message", msg, &tarantool.BoxError{Type: "DLM_IN_USE", Code: 4475983}, dlm.ErrInUse},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			assertMirroredAnswer(t, tc.legacy, tc.stack, tc.kind)
		})
	}
}

func TestTransactionConflictClassification(t *testing.T) {
	t.Parallel()

	msg := "Transaction has been aborted by conflict"
	resp := hookResponse(t, dlm.NewAcquire("report-builder", 60),
		errorBody(t, msg, &tarantool.BoxError{Type: "ClientError", Code: 97, Msg: msg}))
	var unused dlm.AcquireResult
	err := resp.DecodeTyped(&unused)
	require.Error(t, err, "DecodeTyped succeeded on an error answer, want the mirrored conflict")

	var mirrored *dlm.Error
	require.ErrorAs(t, err, &mirrored, "want a mirrored dlm.Error")
	require.Equal(t, "ClientError", mirrored.Type, "want the core's class name")
	require.Equal(t, dlm.ErrTransactionConflict.Code, mirrored.Code, "want ER_TRANSACTION_CONFLICT")
	require.Equal(t, msg, mirrored.Msg, "want the server's message")

	require.ErrorIs(t, err, dlm.ErrTransactionConflict, "want the conflict classification")
	require.ErrorIs(t, dlm.ErrTransactionConflict, err, "want the symmetric match")
	for _, other := range allKinds {
		if other == dlm.ErrTransactionConflict {
			continue
		}
		require.NotErrorIs(t, err, other, "want no dlm kind")
	}
	require.ErrorIs(t, fmt.Errorf("acquire failed: %w", err), dlm.ErrTransactionConflict, "the conflict survives a wrap")

	var serr tarantool.ServerError
	require.ErrorAs(t, err, &serr, "want the connector's server error in the chain")
}

func TestMirrorPassThrough(t *testing.T) {
	t.Parallel()

	msg := "server says no"
	cases := []struct {
		name string
		body []byte
	}{
		{"core error", errorBody(t, msg, &tarantool.BoxError{Type: "ClientError", Code: 7, Msg: msg})},
		{"core access denied", errorBody(t, msg, &tarantool.BoxError{Type: "AccessDeniedError", Code: 42, Msg: msg})},
		{"sync quorum timeout", errorBody(t, msg, &tarantool.BoxError{Type: "ClientError", Code: 216, Msg: msg})},
		{"conflict neighbor code", errorBody(t, msg, &tarantool.BoxError{Type: "ClientError", Code: 98, Msg: msg})},
		{"foreign name over the conflict code", errorBody(t, msg, &tarantool.BoxError{Type: "AccessDeniedError", Code: 97, Msg: msg})},
		{"dlm name over a foreign code", errorBody(t, msg, &tarantool.BoxError{Type: "DLM_IN_USE", Code: 999999, Msg: msg})},
		{"unknown dlm kind", errorBody(t, msg, &tarantool.BoxError{Type: "DLM_NEW_KIND", Code: 4475988, Msg: msg})},
		{"no extended stack", errorBody(t, msg, nil)},
		{"malformed acquire answer", hexBody(t, "81309181a575736572a26d65")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var res dlm.AcquireResult
			gotErr := hookResponse(t, dlm.NewAcquire("report-builder", 60), tc.body).DecodeTyped(&res)
			require.Error(t, gotErr, "DecodeTyped succeeded, want the pass-through error")
			plain, err := tarantool.DecodeBaseResponse(tarantool.Header{Error: headerErrCode}, bytes.NewReader(tc.body))
			require.NoError(t, err, "DecodeBaseResponse failed")
			wantErr := plain.DecodeTyped(&dlm.AcquireResult{})
			require.EqualError(t, gotErr, wantErr.Error(), "want the plain error")
			assertNoKind(t, gotErr)
		})
	}
	t.Run("success answer", func(t *testing.T) {
		t.Parallel()
		body := hexBody(t, "81309181a5746f6b656ea26d65")
		var res dlm.AcquireResult
		err := hookResponse(t, dlm.NewAcquire("report-builder", 60), body).DecodeTyped(&res)
		require.NoError(t, err, "DecodeTyped failed")
		require.Equal(t, "me", res.Token, "want the granted token")
	})
}

func TestMirrorNeverMintsKinds(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		err  error
	}{
		{"acquire empty name", dlm.NewAcquire("", 60).Body(nil, msgpack.NewEncoder(&bytes.Buffer{}))},
		{"acquire zero ttl", dlm.NewAcquire("report-builder", 0).Body(nil, msgpack.NewEncoder(&bytes.Buffer{}))},
		{"acquire empty token", dlm.NewAcquire("report-builder", 60).Token("").Body(nil, msgpack.NewEncoder(&bytes.Buffer{}))},
		{"acquire negative timeout", dlm.NewAcquire("report-builder", 60).Timeout(-time.Second).Body(nil, msgpack.NewEncoder(&bytes.Buffer{}))},
		{"release empty token", dlm.NewRelease("report-builder").Token("").Body(nil, msgpack.NewEncoder(&bytes.Buffer{}))},
		{"connector protocol error", tarantool.ErrProtocolError},
		{"connection closed", tarantool.ErrConnectionClosed},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.Error(t, tc.err, "got no error, want a client-side failure")
			assertNoKind(t, tc.err)
		})
	}
}

func TestErrorIsPairRule(t *testing.T) {
	t.Parallel()

	held := `lock "report-builder" is held`
	inUse := hookResponse(t, dlm.NewAcquire("report-builder", 60),
		errorBody(t, held, &tarantool.BoxError{Type: "DLM_IN_USE", Code: 4475983, Msg: held}))
	var unused dlm.AcquireResult
	mirrored := inUse.DecodeTyped(&unused)
	require.Error(t, mirrored, "DecodeTyped succeeded on an error answer, want the mirrored kind")
	absent := hookResponse(t, dlm.NewAcquire("report-builder", 60),
		errorBody(t, "no such lock", &tarantool.BoxError{Type: "DLM_NOT_FOUND", Code: 4475984, Msg: "no such lock"}))
	other := absent.DecodeTyped(&unused)
	require.Error(t, other, "DecodeTyped succeeded on an error answer, want the mirrored kind")

	cases := []struct {
		name   string
		got    error
		target error
		want   bool
	}{
		{"mirror matches its kind", mirrored, dlm.ErrInUse, true},
		{"another kind", other, dlm.ErrInUse, false},
		{"foreign code", mirrored, &dlm.Error{Type: "DLM_IN_USE", Code: 999999}, false},
		{"foreign name", mirrored, &dlm.Error{Type: "DLM_OTHER", Code: 4475983}, false},
		{"message ignored", mirrored, &dlm.Error{Type: "DLM_IN_USE", Code: 4475983, Msg: "another message"}, true},
		{"message ignored between kinds", dlm.ErrInUse, &dlm.Error{Type: "DLM_IN_USE", Code: 4475983, Msg: "another message"}, true},
		{"non-kind target", mirrored, errors.New("another error"), false},
		{"different kinds", dlm.ErrInUse, dlm.ErrNotFound, false},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if tc.want {
				require.ErrorIs(t, tc.got, tc.target, "want the match")
				return
			}
			require.NotErrorIs(t, tc.got, tc.target, "want no match")
		})
	}

	t.Run("wrap survival", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, fmt.Errorf("acquire failed: %w", mirrored), dlm.ErrInUse, "the kind survives a wrap")
	})

	t.Run("both directions", func(t *testing.T) {
		t.Parallel()
		require.ErrorIs(t, dlm.ErrInUse, mirrored, "the pair comparison is not symmetric")
		require.NotErrorIs(t, dlm.ErrInUse, other, "the pair comparison is not symmetric")
	})
}

// mirroredAnswer drives a synthetic server answer of the kind's pair
// through the acquire hook and returns the mirrored instance.
func mirroredAnswer(t *testing.T, kind *dlm.Error, msg string) *dlm.Error {
	t.Helper()
	resp := hookResponse(t, dlm.NewAcquire("report-builder", 60),
		errorBody(t, msg, &tarantool.BoxError{Type: kind.Type, Code: kind.Code, Msg: msg}))
	var unused dlm.AcquireResult
	err := resp.DecodeTyped(&unused)
	require.Error(t, err, "DecodeTyped succeeded on an error answer, want the mirrored kind")
	var mirrored *dlm.Error
	require.ErrorAs(t, err, &mirrored, "want a mirrored dlm.Error")
	return mirrored
}

func TestErrorIsRepeatableClassification(t *testing.T) {
	t.Parallel()

	msg := "the server's reason"
	cases := []struct {
		kind *dlm.Error
		want bool
	}{
		{dlm.ErrIllegalParams, false},
		{dlm.ErrInUse, false},
		{dlm.ErrNotFound, false},
		{dlm.ErrStaleToken, false},
		{dlm.ErrNotInitialized, false},
		{dlm.ErrReadOnly, false},
		{dlm.ErrTransactionConflict, true},
	}
	for _, tc := range cases {
		t.Run(tc.kind.Type, func(t *testing.T) {
			t.Parallel()
			require.Equal(t, tc.want, tc.kind.IsRepeatable(), "want the sentinel's verdict")
			mirrored := mirroredAnswer(t, tc.kind, msg)
			require.Equal(t, tc.want, mirrored.IsRepeatable(),
				"want the mirrored answer to agree with its sentinel")
		})
	}
}

func TestErrorIsRepeatableMessageBlind(t *testing.T) {
	t.Parallel()

	one := mirroredAnswer(t, dlm.ErrTransactionConflict, "Transaction has been aborted by conflict")
	two := mirroredAnswer(t, dlm.ErrTransactionConflict, "another abort, another reason")
	require.True(t, one.IsRepeatable(), "want the conflict repeatable")
	require.True(t, two.IsRepeatable(), "want the conflict repeatable whatever message it carries")

	inUse := mirroredAnswer(t, dlm.ErrInUse, `lock "report-builder" is held`)
	require.False(t, inUse.IsRepeatable(), "want the verdict not repeatable whatever message it carries")
}

func TestErrorIsRepeatableUnknownPairs(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		err  *dlm.Error
	}{
		{"unknown dlm kind", &dlm.Error{Type: "DLM_NEW_KIND", Code: 4475999}},
		{"foreign name over the conflict code", &dlm.Error{Type: "AccessDeniedError", Code: 97}},
		{"empty pair", &dlm.Error{}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			require.False(t, tc.err.IsRepeatable(), "an unclassified pair is not repeatable")
		})
	}
}

func TestErrorIsRepeatableUsage(t *testing.T) {
	t.Parallel()

	conflict := mirroredAnswer(t, dlm.ErrTransactionConflict, "Transaction has been aborted by conflict")
	var mirrored *dlm.Error
	require.ErrorAs(t, fmt.Errorf("acquire failed: %w", conflict), &mirrored,
		"want the mirrored conflict through the wrap")
	require.True(t, mirrored.IsRepeatable(), "want the conflict repeatable")

	transport := fmt.Errorf("acquire failed: %w", tarantool.ErrConnectionClosed)
	_, ok := errors.AsType[*dlm.Error](transport)
	require.False(t, ok, "want no dlm.Error for a transport failure")
}
