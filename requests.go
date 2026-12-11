package dlm

import (
	"context"
	"errors"
	"fmt"
	"io"
	"time"

	"github.com/tarantool/go-iproto"
	"github.com/tarantool/go-option"
	"github.com/tarantool/go-tarantool/v3"
	"github.com/vmihailenco/msgpack/v5"
)

// The server constraint: names and tokens are 1..255 bytes, a lease
// counts in whole seconds from one.
const (
	maxNameLen  = 255
	maxTokenLen = 255
	minTTL      = 1
)

const (
	functionAcquire = "dlm.acquire"
	functionRelease = "dlm.release"

	keyToken   = "token"
	keyTimeout = "timeout"
)

var (
	errNameLen   = errors.New("name must be 1..255 bytes")
	errTTL       = errors.New("ttl must be at least 1 second")
	errTokenLen  = errors.New("token must be 1..255 bytes")
	errTimeout   = errors.New("timeout must not be negative")
	errTokenOnce = errors.New("acquire answer must carry exactly one token entry")
)

// Acquire builds a dlm.acquire CALL: take the named lock for
// ttl seconds, refresh the lease when Token carries the token that
// already holds the lock, wait up to Timeout (whole seconds, a
// sub-second duration rounds up) for a conflicting holder to let go.
type Acquire struct {
	name    string
	ttl     uint64
	token   option.String
	timeout option.Generic[time.Duration]
	ctx     context.Context
}

// NewAcquire returns a new Acquire for the lock name
// and the lease ttl in seconds.
func NewAcquire(name string, ttl uint64) Acquire {
	return Acquire{name: name, ttl: ttl}
}

// Token sets the token to fence with. The token that already holds
// the lock refreshes its lease; any other token can only end in the
// server's conflict or stale-token answers. The token is passed back
// verbatim, byte for byte.
func (req Acquire) Token(token string) Acquire {
	req.token = option.SomeString(token)
	return req
}

// Timeout sets how long a conflicting acquire waits for the lock to
// free, Go-style as a time.Duration. The server meters waits in
// whole seconds, so a positive duration rounds up to the next second
// and zero means one attempt, like no timeout at all. A refresh
// never waits, whatever the timeout.
func (req Acquire) Timeout(timeout time.Duration) Acquire {
	req.timeout = option.Some(timeout)
	return req
}

// Context sets the context the request lifetime is bound to.
func (req Acquire) Context(ctx context.Context) Acquire {
	req.ctx = ctx
	return req
}

// Type returns the IPROTO type of the request.
func (req Acquire) Type() iproto.Type {
	return iproto.IPROTO_CALL
}

// Ctx returns the context the request lifetime is bound to.
func (req Acquire) Ctx() context.Context {
	return req.ctx
}

// Async reports that the request expects a response.
func (req Acquire) Async() bool {
	return false
}

// mirroredResponse wraps the connector's response so both decode
// paths run the kind conversion on the error they return; the
// Response factory installs the wrapper before any verdict is known,
// the error is only visible at decode time.
type mirroredResponse struct {
	tarantool.Response
}

// Decode decodes the response, mirroring a server answer of a
// published dlm kind into its Go error value.
func (resp *mirroredResponse) Decode() ([]any, error) {
	vals, err := resp.Response.Decode()
	return vals, mirrorError(err)
}

// DecodeTyped decodes the response into res, mirroring a server
// answer of a published dlm kind into its Go error value.
func (resp *mirroredResponse) DecodeTyped(res any) error {
	return mirrorError(resp.Response.DecodeTyped(res))
}

// Response creates a response for the request.
func (req Acquire) Response(header tarantool.Header, body io.Reader) (tarantool.Response, error) {
	resp, err := tarantool.DecodeBaseResponse(header, body)
	if err != nil {
		return nil, fmt.Errorf("create acquire response: %w", err)
	}
	return &mirroredResponse{Response: resp}, nil
}

// Body fills an msgpack.Encoder with a request body.
func (req Acquire) Body(_ tarantool.SchemaResolver, enc *msgpack.Encoder) error {
	if err := validateName(req.name); err != nil {
		return err
	}
	if req.ttl < minTTL {
		return errTTL
	}
	var token string
	if req.token.IsSome() {
		token = req.token.Unwrap()
		if len(token) < 1 || len(token) > maxTokenLen {
			return errTokenLen
		}
	}
	var timeout uint64
	if req.timeout.IsSome() {
		wait := req.timeout.Unwrap()
		if wait < 0 {
			return errTimeout
		}
		timeout = uint64(ceilSeconds(wait))
	}

	if err := enc.EncodeMapLen(2); err != nil {
		return fmt.Errorf("encode acquire: %w", err)
	}
	if err := enc.EncodeUint(uint64(iproto.IPROTO_FUNCTION_NAME)); err != nil {
		return fmt.Errorf("encode acquire: %w", err)
	}
	if err := enc.EncodeString(functionAcquire); err != nil {
		return fmt.Errorf("encode acquire: %w", err)
	}
	if err := enc.EncodeUint(uint64(iproto.IPROTO_TUPLE)); err != nil {
		return fmt.Errorf("encode acquire: %w", err)
	}

	opts := 0
	if req.token.IsSome() {
		opts++
	}
	if req.timeout.IsSome() {
		opts++
	}
	args := 2
	if opts > 0 {
		args = 3
	}
	if err := enc.EncodeArrayLen(args); err != nil {
		return fmt.Errorf("encode acquire: %w", err)
	}
	if err := enc.EncodeString(req.name); err != nil {
		return fmt.Errorf("encode acquire: %w", err)
	}
	if err := enc.EncodeUint(req.ttl); err != nil {
		return fmt.Errorf("encode acquire: %w", err)
	}
	if opts == 0 {
		return nil
	}
	if err := enc.EncodeMapLen(opts); err != nil {
		return fmt.Errorf("encode acquire: %w", err)
	}
	if req.token.IsSome() {
		if err := enc.EncodeString(keyToken); err != nil {
			return fmt.Errorf("encode acquire: %w", err)
		}
		if err := enc.EncodeString(token); err != nil {
			return fmt.Errorf("encode acquire: %w", err)
		}
	}
	if req.timeout.IsSome() {
		if err := enc.EncodeString(keyTimeout); err != nil {
			return fmt.Errorf("encode acquire: %w", err)
		}
		if err := enc.EncodeUint(timeout); err != nil {
			return fmt.Errorf("encode acquire: %w", err)
		}
	}
	return nil
}

// Release builds a dlm.release CALL: delete the named lock
// when Token is the one that holds it. Without a token the release
// carries the server's NULL token and can only end in the server's
// stale-token or not-found answers.
type Release struct {
	name  string
	token option.String
	ctx   context.Context
}

// NewRelease returns a new Release for the lock name.
func NewRelease(name string) Release {
	return Release{name: name}
}

// Token sets the token to release with. Only the token that
// currently holds the lock deletes it.
func (req Release) Token(token string) Release {
	req.token = option.SomeString(token)
	return req
}

// Context sets the context the request lifetime is bound to.
func (req Release) Context(ctx context.Context) Release {
	req.ctx = ctx
	return req
}

// Type returns the IPROTO type of the request.
func (req Release) Type() iproto.Type {
	return iproto.IPROTO_CALL
}

// Ctx returns the context the request lifetime is bound to.
func (req Release) Ctx() context.Context {
	return req.ctx
}

// Async reports that the request expects a response.
func (req Release) Async() bool {
	return false
}

// Response creates a response for the request.
func (req Release) Response(header tarantool.Header, body io.Reader) (tarantool.Response, error) {
	resp, err := tarantool.DecodeBaseResponse(header, body)
	if err != nil {
		return nil, fmt.Errorf("create release response: %w", err)
	}
	return &mirroredResponse{Response: resp}, nil
}

// Body fills an msgpack.Encoder with a request body.
func (req Release) Body(_ tarantool.SchemaResolver, enc *msgpack.Encoder) error {
	if err := validateName(req.name); err != nil {
		return err
	}
	var token string
	if req.token.IsSome() {
		token = req.token.Unwrap()
		if len(token) < 1 || len(token) > maxTokenLen {
			return errTokenLen
		}
	}

	if err := enc.EncodeMapLen(2); err != nil {
		return fmt.Errorf("encode release: %w", err)
	}
	if err := enc.EncodeUint(uint64(iproto.IPROTO_FUNCTION_NAME)); err != nil {
		return fmt.Errorf("encode release: %w", err)
	}
	if err := enc.EncodeString(functionRelease); err != nil {
		return fmt.Errorf("encode release: %w", err)
	}
	if err := enc.EncodeUint(uint64(iproto.IPROTO_TUPLE)); err != nil {
		return fmt.Errorf("encode release: %w", err)
	}
	if err := enc.EncodeArrayLen(2); err != nil {
		return fmt.Errorf("encode release: %w", err)
	}
	if err := enc.EncodeString(req.name); err != nil {
		return fmt.Errorf("encode release: %w", err)
	}
	if req.token.IsSome() {
		if err := enc.EncodeString(token); err != nil {
			return fmt.Errorf("encode release: %w", err)
		}
	} else if err := enc.EncodeNil(); err != nil {
		return fmt.Errorf("encode release: %w", err)
	}
	return nil
}

// AcquireResult is the dlm.acquire answer: the token that now holds
// the lock. Read it from a Future with GetTyped.
type AcquireResult struct {
	Token string
}

// DecodeMsgpack decodes the CALL answer: an array of one map whose
// token entry carries the holding token.
func (res *AcquireResult) DecodeMsgpack(dec *msgpack.Decoder) error {
	n, err := dec.DecodeArrayLen()
	if err != nil {
		return fmt.Errorf("decode acquire answer: %w", err)
	}
	if n != 1 {
		return fmt.Errorf("decode acquire answer: array of %d elements, want exactly one", n)
	}
	m, err := dec.DecodeMapLen()
	if err != nil {
		return fmt.Errorf("decode acquire answer: %w", err)
	}
	tokens := 0
	for ; m > 0; m-- {
		key, err := dec.DecodeString()
		if err != nil {
			return fmt.Errorf("decode acquire answer key: %w", err)
		}
		if key != keyToken {
			if err := dec.Skip(); err != nil {
				return fmt.Errorf("decode acquire answer: %w", err)
			}
			continue
		}
		tokens++
		if tokens > 1 {
			return errTokenOnce
		}
		res.Token, err = dec.DecodeString()
		if err != nil {
			return fmt.Errorf("decode acquire answer token: %w", err)
		}
	}
	if tokens != 1 {
		return errTokenOnce
	}
	return nil
}

// validateName checks the lock name against the server constraint:
// 1..255 bytes, any bytes are legal content.
func validateName(name string) error {
	if len(name) < 1 || len(name) > maxNameLen {
		return errNameLen
	}
	return nil
}

// ceilSeconds rounds a duration up to the next whole second, so a
// sub-second wait keeps the caller's intent on the wire.
func ceilSeconds(d time.Duration) int64 {
	seconds := int64(d / time.Second)
	if d%time.Second != 0 {
		seconds++
	}
	return seconds
}
