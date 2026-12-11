package dlm_test

import (
	"bytes"
	"encoding/hex"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tarantool/go-iproto"
	"github.com/tarantool/go-tarantool/v3"
	"github.com/vmihailenco/msgpack/v5"

	"github.com/oleg-jukovec/go-dlm"
)

var _ tarantool.Request = dlm.Acquire{}
var _ tarantool.Request = dlm.Release{}

// encodeRequest renders the full Body encoding of a request.
func encodeRequest(t *testing.T, req tarantool.Request) []byte {
	t.Helper()
	var buf bytes.Buffer
	buf.Grow(1024)
	enc := msgpack.NewEncoder(&buf)
	if err := req.Body(nil, enc); err != nil {
		t.Fatalf("Body failed: %v", err)
	}
	return buf.Bytes()
}

// The golden fixtures are the exact msgpack bytes of an IPROTO CALL
// body: a map of two entries, the IPROTO_FUNCTION_NAME key (0x22) with
// the procedure name and the IPROTO_TUPLE key (0x21) with the argument
// array. The long-name and long-token fixtures append the str8 header
// d9ff followed by the byte 0x61 repeated to the length limit.
const (
	longHex     = "d9ff"
	longRepeats = 255
)

func TestBodyGolden(t *testing.T) {
	t.Parallel()

	longHexTail := strings.Repeat("61", longRepeats)
	cases := []struct {
		name string
		req  tarantool.Request
		want string
	}{
		{
			name: "acquire without options",
			req:  dlm.NewAcquire("report-builder", 60),
			want: "8222ab646c6d2e616371756972652192ae7265706f72742d6275696c6465723c",
		},
		{
			name: "acquire with a token",
			req:  dlm.NewAcquire("report-builder", 60).Token("me"),
			want: "8222ab646c6d2e616371756972652193ae7265706f72742d6275696c6465723c81a5746f6b656ea26d65",
		},
		{
			name: "acquire with a timeout",
			req:  dlm.NewAcquire("report-builder", 60).Timeout(10 * time.Second),
			want: "8222ab646c6d2e616371756972652193ae7265706f72742d6275696c6465723c81a774696d656f75740a",
		},
		{
			name: "acquire with a token and a timeout",
			req:  dlm.NewAcquire("report-builder", 60).Token("me").Timeout(10 * time.Second),
			want: "8222ab646c6d2e616371756972652193ae7265706f72742d6275696c6465723c82a5746f6b656ea26d65a774696d656f75740a",
		},
		{
			name: "release with a token",
			req:  dlm.NewRelease("report-builder").Token("me"),
			want: "8222ab646c6d2e72656c656173652192ae7265706f72742d6275696c646572a26d65",
		},
		{
			name: "release without a token",
			req:  dlm.NewRelease("report-builder"),
			want: "8222ab646c6d2e72656c656173652192ae7265706f72742d6275696c646572c0",
		},
		{
			name: "acquire with a zero timeout",
			req:  dlm.NewAcquire("report-builder", 60).Timeout(0),
			want: "8222ab646c6d2e616371756972652193ae7265706f72742d6275696c6465723c81a774696d656f757400",
		},
		{
			name: "acquire with a sub-second timeout rounding up",
			req:  dlm.NewAcquire("report-builder", 60).Timeout(100 * time.Millisecond),
			want: "8222ab646c6d2e616371756972652193ae7265706f72742d6275696c6465723c81a774696d656f757401",
		},
		{
			name: "acquire with a timeout rounding up to two seconds",
			req:  dlm.NewAcquire("report-builder", 60).Timeout(1200 * time.Millisecond),
			want: "8222ab646c6d2e616371756972652193ae7265706f72742d6275696c6465723c81a774696d656f757402",
		},
		{
			name: "acquire with a one-byte name and ttl one",
			req:  dlm.NewAcquire("a", 1),
			want: "8222ab646c6d2e616371756972652192a16101",
		},
		{
			name: "acquire with a 255-byte name",
			req:  dlm.NewAcquire(strings.Repeat("a", longRepeats), 60),
			want: "8222ab646c6d2e616371756972652192" + longHex + longHexTail + "3c",
		},
		{
			name: "acquire with a 255-byte token",
			req:  dlm.NewAcquire("report-builder", 60).Token(strings.Repeat("a", longRepeats)),
			want: "8222ab646c6d2e616371756972652193ae7265706f72742d6275696c6465723c81a5746f6b656e" + longHex + longHexTail,
		},
		{
			name: "release with a 255-byte token",
			req:  dlm.NewRelease("report-builder").Token(strings.Repeat("a", longRepeats)),
			want: "8222ab646c6d2e72656c656173652192ae7265706f72742d6275696c646572" + longHex + longHexTail,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			got := encodeRequest(t, tc.req)
			if want, err := hex.DecodeString(tc.want); err != nil || !bytes.Equal(got, want) {
				t.Fatalf("Body encoding = %x, want %s", got, tc.want)
			}
		})
	}
}

func TestBodyValidation(t *testing.T) {
	t.Parallel()

	longName := strings.Repeat("a", longRepeats+1)
	longToken := strings.Repeat("a", longRepeats+1)
	cases := []struct {
		name    string
		req     tarantool.Request
		wantErr string
	}{
		{"acquire empty name", dlm.NewAcquire("", 60), "name must be 1..255 bytes"},
		{"acquire 256-byte name", dlm.NewAcquire(longName, 60), "name must be 1..255 bytes"},
		{"acquire zero ttl", dlm.NewAcquire("report-builder", 0), "ttl must be at least 1 second"},
		{"acquire empty token", dlm.NewAcquire("report-builder", 60).Token(""), "token must be 1..255 bytes"},
		{"acquire 256-byte token", dlm.NewAcquire("report-builder", 60).Token(longToken), "token must be 1..255 bytes"},
		{"acquire negative timeout", dlm.NewAcquire("report-builder", 60).Timeout(-time.Second), "timeout must not be negative"},
		{"release empty name", dlm.NewRelease(""), "name must be 1..255 bytes"},
		{"release empty token", dlm.NewRelease("report-builder").Token(""), "token must be 1..255 bytes"},
		{"release 256-byte token", dlm.NewRelease("report-builder").Token(longToken), "token must be 1..255 bytes"},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			var buf bytes.Buffer
			enc := msgpack.NewEncoder(&buf)
			err := tc.req.Body(nil, enc)
			if err == nil || err.Error() != tc.wantErr {
				t.Fatalf("Body error = %v, want %q", err, tc.wantErr)
			}
		})
	}
}

func TestBodyEncodeErrors(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		req  tarantool.Request
	}{
		{"acquire", dlm.NewAcquire("report-builder", 60).Token("me").Timeout(10 * time.Second)},
		{"release with a token", dlm.NewRelease("report-builder").Token("me")},
		{"release without a token", dlm.NewRelease("report-builder")},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			for fails := 1; ; fails++ {
				err := tc.req.Body(nil, msgpack.NewEncoder(&brokenWriter{limit: fails}))
				if err == nil {
					if fails == 1 {
						t.Fatal("Body succeeded on a failing writer")
					}
					return
				}
				if !errors.Is(err, errBrokenWriter) {
					t.Fatalf("Body error on write %d = %v, want a broken-writer error", fails, err)
				}
			}
		})
	}
}

func TestAcquireResultDecodeMsgpack(t *testing.T) {
	t.Parallel()

	longToken := strings.Repeat("a", longRepeats)
	cases := []struct {
		name    string
		data    string
		want    string
		wantErr bool
	}{
		{
			name: "reference answer",
			data: "91" + "81a5746f6b656ea26d65",
			want: "me",
		},
		{
			name: "255-byte token",
			data: "91" + "81a5746f6b656e" + longHex + strings.Repeat("61", longRepeats),
			want: longToken,
		},
		{
			name: "unknown entry skipped",
			data: "9182a5746f6b656ea26d65a5657874726101",
			want: "me",
		},
		{
			name:    "array of zero elements",
			data:    "90",
			wantErr: true,
		},
		{
			name:    "array of two elements",
			data:    "92" + "81a5746f6b656ea26d65" + "81a5746f6b656ea26d65",
			wantErr: true,
		},
		{
			name:    "no token entry",
			data:    "91" + "81a575736572a26d65",
			wantErr: true,
		},
		{
			name:    "doubled token entry",
			data:    "91" + "82a5746f6b656ea26d65a5746f6b656ea26d65",
			wantErr: true,
		},
		{
			name:    "non-string token",
			data:    "91" + "81a5746f6b656e01",
			wantErr: true,
		},
		{
			name:    "non-map element",
			data:    "91" + "a26d65",
			wantErr: true,
		},
		{
			name:    "non-array answer",
			data:    "01",
			wantErr: true,
		},
		{
			name:    "non-string map key",
			data:    "918101a26d65",
			wantErr: true,
		},
		{
			name:    "broken value after an unknown key",
			data:    "9182a56578747261",
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			data, err := hex.DecodeString(tc.data)
			if err != nil {
				t.Fatalf("bad fixture hex: %v", err)
			}
			dec := msgpack.NewDecoder(bytes.NewReader(data))
			var res dlm.AcquireResult
			err = res.DecodeMsgpack(dec)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("DecodeMsgpack succeeded with token %q, want an error", res.Token)
				}
				return
			}
			if err != nil {
				t.Fatalf("DecodeMsgpack failed: %v", err)
			}
			if res.Token != tc.want {
				t.Fatalf("Token = %q, want %q", res.Token, tc.want)
			}
		})
	}
}

func TestAcquireResultDecodeTyped(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		answer  string
		want    string
		wantErr bool
	}{
		{
			name:   "reference acquire answer",
			answer: "81309181a5746f6b656ea26d65",
			want:   "me",
		},
		{
			name:    "malformed acquire answer",
			answer:  "81309181a575736572a26d65",
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			body, err := hex.DecodeString(tc.answer)
			if err != nil {
				t.Fatalf("bad fixture hex: %v", err)
			}
			resp, err := tarantool.DecodeBaseResponse(tarantool.Header{}, bytes.NewReader(body))
			if err != nil {
				t.Fatalf("DecodeBaseResponse failed: %v", err)
			}
			var res dlm.AcquireResult
			err = resp.DecodeTyped(&res)
			if tc.wantErr {
				if err == nil {
					t.Fatalf("DecodeTyped succeeded with token %q, want an error", res.Token)
				}
				return
			}
			if err != nil {
				t.Fatalf("DecodeTyped failed: %v", err)
			}
			if res.Token != tc.want {
				t.Fatalf("Token = %q, want %q", res.Token, tc.want)
			}
		})
	}
}

func TestBodyAllocs(t *testing.T) {
	// AllocsPerRun pins GOMAXPROCS, so the test stays sequential.
	cases := []struct {
		name string
		req  tarantool.Request
	}{
		{
			name: "acquire with a token and a timeout",
			req:  dlm.NewAcquire("report-builder", 60).Token("me").Timeout(10 * time.Second),
		},
		{
			name: "release with a token",
			req:  dlm.NewRelease("report-builder").Token("me"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			var buf bytes.Buffer
			buf.Grow(128)
			enc := msgpack.NewEncoder(&buf)
			var bodyErr error
			allocs := testing.AllocsPerRun(100, func() {
				buf.Reset()
				bodyErr = tc.req.Body(nil, enc)
			})
			if bodyErr != nil {
				t.Fatalf("Body failed: %v", bodyErr)
			}
			if allocs != 0 {
				t.Fatalf("Body allocated %v times, want 0", allocs)
			}
		})
	}
}

func TestAcquireResultDecodeTypedAllocs(t *testing.T) {
	// AllocsPerRun pins GOMAXPROCS, so the test stays sequential.
	body, err := hex.DecodeString("81309181a5746f6b656ea26d65")
	if err != nil {
		t.Fatalf("bad fixture hex: %v", err)
	}
	resp, err := tarantool.DecodeBaseResponse(tarantool.Header{}, bytes.NewReader(body))
	if err != nil {
		t.Fatalf("DecodeBaseResponse failed: %v", err)
	}
	var decodeErr error
	allocs := testing.AllocsPerRun(100, func() {
		var res dlm.AcquireResult
		decodeErr = resp.DecodeTyped(&res)
	})
	if decodeErr != nil {
		t.Fatalf("DecodeTyped failed: %v", decodeErr)
	}
	if allocs > 3 {
		t.Fatalf("DecodeTyped allocated %v times, want at most 3", allocs)
	}
}

func TestRequestContract(t *testing.T) {
	t.Parallel()

	answer, err := hex.DecodeString("81309181a5746f6b656ea26d65")
	if err != nil {
		t.Fatalf("bad fixture hex: %v", err)
	}
	cases := []struct {
		name string
		req  tarantool.Request
	}{
		{
			name: "acquire",
			req:  dlm.NewAcquire("report-builder", 60).Token("me").Timeout(10 * time.Second),
		},
		{
			name: "release",
			req:  dlm.NewRelease("report-builder").Token("me"),
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			if got := tc.req.Type(); got != iproto.IPROTO_CALL {
				t.Fatalf("Type() = %v, want IPROTO_CALL", got)
			}
			if tc.req.Async() {
				t.Fatal("Async() = true, want false")
			}
			if tc.req.Ctx() != nil {
				t.Fatal("Ctx() is not nil before Context is set")
			}
			resp, err := tc.req.Response(tarantool.Header{}, bytes.NewReader(answer))
			if err != nil {
				t.Fatalf("Response failed: %v", err)
			}
			var res dlm.AcquireResult
			if err := resp.DecodeTyped(&res); err != nil {
				t.Fatalf("DecodeTyped failed: %v", err)
			}
			if res.Token != "me" {
				t.Fatalf("Token = %q, want %q", res.Token, "me")
			}
		})
	}
}

func TestRequestContext(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	acquire := dlm.NewAcquire("report-builder", 60).Context(ctx)
	if acquire.Ctx() != ctx {
		t.Fatal("acquire lost the context")
	}
	release := dlm.NewRelease("report-builder").Context(ctx)
	if release.Ctx() != ctx {
		t.Fatal("release lost the context")
	}
}

var errBrokenBody = errors.New("broken body")

var errBrokenWriter = errors.New("broken writer")

// brokenWriter fails the write numbered limit and every write after
// it, so the encoder's write that number drives its error branch.
type brokenWriter struct {
	writes int
	limit  int
}

func (w *brokenWriter) Write(p []byte) (int, error) {
	w.writes++
	if w.writes >= w.limit {
		return 0, errBrokenWriter
	}
	return len(p), nil
}

func (w *brokenWriter) WriteByte(c byte) error {
	_, err := w.Write([]byte{c})
	return err
}

type errReader struct{}

func (errReader) Read([]byte) (int, error) {
	return 0, errBrokenBody
}

func TestResponseError(t *testing.T) {
	t.Parallel()

	if _, err := dlm.NewAcquire("report-builder", 60).Response(tarantool.Header{}, errReader{}); !errors.Is(err, errBrokenBody) {
		t.Fatalf("Response error = %v, want a broken-body error", err)
	}
	if _, err := dlm.NewRelease("report-builder").Response(tarantool.Header{}, errReader{}); !errors.Is(err, errBrokenBody) {
		t.Fatalf("Response error = %v, want a broken-body error", err)
	}
}

func TestResponseMirrorsKind(t *testing.T) {
	t.Parallel()

	msg := "the server's reason"
	cases := []struct {
		name  string
		req   tarantool.Request
		stack *tarantool.BoxError
		kind  *dlm.Error
	}{
		{
			name:  "acquire, direct shape",
			req:   dlm.NewAcquire("report-builder", 60),
			stack: &tarantool.BoxError{Type: "DLM_IN_USE", Code: 4475983, Msg: msg},
			kind:  dlm.ErrInUse,
		},
		{
			name:  "acquire, wrapped shape",
			req:   dlm.NewAcquire("report-builder", 60),
			stack: &tarantool.BoxError{Type: "CustomError", Code: 4475985, Msg: msg, Fields: map[string]any{"custom_type": "DLM_STALE_TOKEN"}},
			kind:  dlm.ErrStaleToken,
		},
		{
			name:  "release, direct shape",
			req:   dlm.NewRelease("report-builder"),
			stack: &tarantool.BoxError{Type: "DLM_NOT_FOUND", Code: 4475984, Msg: msg},
			kind:  dlm.ErrNotFound,
		},
		{
			name:  "release, wrapped shape",
			req:   dlm.NewRelease("report-builder"),
			stack: &tarantool.BoxError{Type: "CustomError", Code: 4475987, Msg: msg, Fields: map[string]any{"custom_type": "DLM_READ_ONLY"}},
			kind:  dlm.ErrReadOnly,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			body := errorBody(t, msg, tc.stack)
			resp, err := tc.req.Response(tarantool.Header{Error: headerErrCode}, bytes.NewReader(body))
			if err != nil {
				t.Fatalf("Response failed: %v", err)
			}
			var res dlm.AcquireResult
			if err := resp.DecodeTyped(&res); !errors.Is(err, tc.kind) {
				t.Fatalf("DecodeTyped error = %v, want the mirrored %v", err, tc.kind)
			}
			if _, err := resp.Decode(); !errors.Is(err, tc.kind) {
				t.Fatalf("Decode error = %v, want the mirrored %v", err, tc.kind)
			}
		})
	}
}

func TestResponseSuccessThroughHook(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		answer  string
		want    string
		wantErr bool
	}{
		{
			name:   "reference acquire answer",
			answer: "81309181a5746f6b656ea26d65",
			want:   "me",
		},
		{
			name:    "malformed acquire answer",
			answer:  "81309181a575736572a26d65",
			wantErr: true,
		},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			body := hexBody(t, tc.answer)
			plain, err := tarantool.DecodeBaseResponse(tarantool.Header{}, bytes.NewReader(body))
			if err != nil {
				t.Fatalf("DecodeBaseResponse failed: %v", err)
			}
			var wantRes dlm.AcquireResult
			wantErr := plain.DecodeTyped(&wantRes)
			resp, err := dlm.NewAcquire("report-builder", 60).Response(tarantool.Header{}, bytes.NewReader(body))
			if err != nil {
				t.Fatalf("Response failed: %v", err)
			}
			var res dlm.AcquireResult
			gotErr := resp.DecodeTyped(&res)
			if tc.wantErr {
				if gotErr == nil || gotErr.Error() != wantErr.Error() {
					t.Fatalf("DecodeTyped error = %v, want the plain %v", gotErr, wantErr)
				}
				return
			}
			if gotErr != nil {
				t.Fatalf("DecodeTyped failed: %v", gotErr)
			}
			if res.Token != wantRes.Token || res.Token != tc.want {
				t.Fatalf("Token = %q, want %q", res.Token, tc.want)
			}
		})
	}
}
