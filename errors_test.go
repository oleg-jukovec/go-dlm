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

	"github.com/tarantool/go-iproto"
	"github.com/tarantool/go-tarantool/v3"
	"github.com/vmihailenco/msgpack/v5"

	"github.com/oleg-jukovec/go-dlm"
)

// headerErrCode is the lossy header code a dlm answer carries on the
// wire; the classification never reads it.
const headerErrCode = iproto.Error(19535)

// allKinds lists the six published kinds for the no-other-kind
// checks.
var allKinds = []*dlm.Error{
	dlm.ErrIllegalParams,
	dlm.ErrInUse,
	dlm.ErrNotFound,
	dlm.ErrStaleToken,
	dlm.ErrNotInitialized,
	dlm.ErrReadOnly,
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
		if err != nil {
			t.Fatalf("encode the error body: %v", err)
		}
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
	if err != nil {
		t.Fatalf("bad fixture hex: %v", err)
	}
	return body
}

// hookResponse drives an answer body through the request's Response
// factory — the hook that mirrors server kinds at decode time.
func hookResponse(t *testing.T, req tarantool.Request, body []byte) tarantool.Response {
	t.Helper()
	resp, err := req.Response(tarantool.Header{Error: headerErrCode}, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("Response failed: %v", err)
	}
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
	if got == nil {
		t.Fatal("DecodeTyped succeeded on an error answer, want the mirrored kind")
	}
	if !errors.Is(got, kind) {
		t.Fatalf("errors.Is(%v, %v) = false, want true", got, kind)
	}
	for _, other := range allKinds {
		if other != kind && errors.Is(got, other) {
			t.Fatalf("errors.Is(%v, %v) = true, want false", got, other)
		}
	}
	var mirrored *dlm.Error
	if !errors.As(got, &mirrored) {
		t.Fatalf("error %v carries no mirrored dlm.Error", got)
	}
	if mirrored.Type != kind.Type || mirrored.Code != kind.Code {
		t.Fatalf("mirrored error = %v, want the %s pair", mirrored, kind.Type)
	}
	if mirrored.Msg != stack.Msg {
		t.Fatalf("mirrored message = %q, want the stack message %q", mirrored.Msg, stack.Msg)
	}
	want := kind.Type
	if stack.Msg != "" {
		want += ": " + stack.Msg
	}
	if text := mirrored.Error(); text != want {
		t.Fatalf("Error() = %q, want %q", text, want)
	}
	var unwrapped tarantool.ServerError
	if !errors.As(mirrored.Unwrap(), &unwrapped) {
		t.Fatalf("Unwrap() = %v, want the connector's server error", mirrored.Unwrap())
	}
	if unwrapped.ExtendedInfo == nil || unwrapped.ExtendedInfo.Type != stack.Type {
		t.Fatalf("unwrapped extended info = %+v, want the %s stack", unwrapped.ExtendedInfo, stack.Type)
	}
	if _, ok := errors.AsType[tarantool.ServerError](got); !ok {
		t.Fatalf("error %v does not keep the connector's server error in the chain", got)
	}
}

// assertNoKind checks that an error classifies as no dlm kind: the
// client mints kinds only from published server answers.
func assertNoKind(t *testing.T, err error) {
	t.Helper()
	for _, kind := range allKinds {
		if errors.Is(err, kind) {
			t.Fatalf("errors.Is(%v, %v) = true, want false", err, kind)
		}
	}
	if _, ok := errors.AsType[*dlm.Error](err); ok {
		t.Fatal("the error carries a mirrored dlm.Error, want none")
	}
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
	}
	for _, tc := range cases {
		t.Run(tc.typ, func(t *testing.T) {
			t.Parallel()
			if tc.kind.Type != tc.typ || tc.kind.Code != tc.code {
				t.Fatalf("kind = %s/%d, want %s/%d", tc.kind.Type, tc.kind.Code, tc.typ, tc.code)
			}
			if tc.kind.Msg != "" {
				t.Fatalf("kind carries a message %q, want none", tc.kind.Msg)
			}
			if tc.kind.Unwrap() != nil {
				t.Fatal("kind wraps an error, want none")
			}
			if got := tc.kind.Error(); got != tc.typ {
				t.Fatalf("Error() = %q, want the bare name %q", got, tc.typ)
			}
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

func TestMirrorPassThrough(t *testing.T) {
	t.Parallel()

	msg := "server says no"
	cases := []struct {
		name string
		body []byte
	}{
		{"core error", errorBody(t, msg, &tarantool.BoxError{Type: "ClientError", Code: 7, Msg: msg})},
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
			if gotErr == nil {
				t.Fatal("DecodeTyped succeeded, want the pass-through error")
			}
			plain, err := tarantool.DecodeBaseResponse(tarantool.Header{Error: headerErrCode}, bytes.NewReader(tc.body))
			if err != nil {
				t.Fatalf("DecodeBaseResponse failed: %v", err)
			}
			wantErr := plain.DecodeTyped(&dlm.AcquireResult{})
			if gotErr.Error() != wantErr.Error() {
				t.Fatalf("hooked error = %v, want the plain %v", gotErr, wantErr)
			}
			assertNoKind(t, gotErr)
		})
	}
	t.Run("success answer", func(t *testing.T) {
		t.Parallel()
		body := hexBody(t, "81309181a5746f6b656ea26d65")
		var res dlm.AcquireResult
		if err := hookResponse(t, dlm.NewAcquire("report-builder", 60), body).DecodeTyped(&res); err != nil {
			t.Fatalf("DecodeTyped failed: %v", err)
		}
		if res.Token != "me" {
			t.Fatalf("Token = %q, want %q", res.Token, "me")
		}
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
			if tc.err == nil {
				t.Fatal("got no error, want a client-side failure")
			}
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
	if mirrored == nil {
		t.Fatal("DecodeTyped succeeded on an error answer, want the mirrored kind")
	}
	absent := hookResponse(t, dlm.NewAcquire("report-builder", 60),
		errorBody(t, "no such lock", &tarantool.BoxError{Type: "DLM_NOT_FOUND", Code: 4475984, Msg: "no such lock"}))
	other := absent.DecodeTyped(&unused)
	if other == nil {
		t.Fatal("DecodeTyped succeeded on an error answer, want the mirrored kind")
	}

	if !errors.Is(mirrored, dlm.ErrInUse) {
		t.Fatalf("errors.Is(%v, dlm.ErrInUse) = false, want true", mirrored)
	}
	if !errors.Is(dlm.ErrInUse, mirrored) { //nolint:staticcheck // SA1032: the kind in the error position is the point of the symmetry check.
		t.Fatal("the pair comparison is not symmetric")
	}
	if errors.Is(other, dlm.ErrInUse) || errors.Is(dlm.ErrInUse, other) { //nolint:staticcheck // SA1032: the kind in the error position is the point of the symmetry check.
		t.Fatalf("errors.Is matched a foreign pair: %v", other)
	}
	if !errors.Is(fmt.Errorf("acquire failed: %w", mirrored), dlm.ErrInUse) {
		t.Fatal("errors.Is lost the kind through a wrap")
	}
	if errors.Is(mirrored, &dlm.Error{Type: "DLM_IN_USE", Code: 999999}) {
		t.Fatal("a foreign code matched")
	}
	if errors.Is(mirrored, &dlm.Error{Type: "DLM_OTHER", Code: 4475983}) {
		t.Fatal("a foreign name matched")
	}
	if !errors.Is(mirrored, &dlm.Error{Type: "DLM_IN_USE", Code: 4475983, Msg: "another message"}) {
		t.Fatal("the message took part in the match")
	}
	if errors.Is(mirrored, errors.New("another error")) || errors.Is(mirrored, nil) {
		t.Fatal("matched a non-kind target")
	}
	kind := &dlm.Error{Type: "DLM_IN_USE", Code: 4475983, Msg: "another message"}
	if !errors.Is(dlm.ErrInUse, kind) { //nolint:staticcheck // SA1032: the kind in the error position is the point of the symmetry check.
		t.Fatal("kind values stopped matching the same pair")
	}
	if errors.Is(dlm.ErrInUse, dlm.ErrNotFound) {
		t.Fatal("kinds of different pairs matched")
	}
}
