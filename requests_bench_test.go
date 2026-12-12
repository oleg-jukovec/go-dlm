package dlm_test

import (
	"bytes"
	"encoding/hex"
	"testing"
	"time"

	"github.com/stretchr/testify/require"
	"github.com/tarantool/go-tarantool/v3"
	"github.com/vmihailenco/msgpack/v5"

	"github.com/oleg-jukovec/go-dlm"
)

func BenchmarkAcquireBody(b *testing.B) {
	b.ReportAllocs()
	req := dlm.NewAcquire("report-builder", 60).Token("me").Timeout(10 * time.Second)
	var buf bytes.Buffer
	buf.Grow(128)
	enc := msgpack.NewEncoder(&buf)
	for b.Loop() {
		buf.Reset()
		err := req.Body(nil, enc)
		require.NoError(b, err)
	}
}

func BenchmarkReleaseBody(b *testing.B) {
	b.ReportAllocs()
	req := dlm.NewRelease("report-builder").Token("me")
	var buf bytes.Buffer
	buf.Grow(128)
	enc := msgpack.NewEncoder(&buf)
	for b.Loop() {
		buf.Reset()
		err := req.Body(nil, enc)
		require.NoError(b, err)
	}
}

func BenchmarkAcquireResultDecodeTyped(b *testing.B) {
	b.ReportAllocs()
	body, err := hex.DecodeString("81309181a5746f6b656ea26d65")
	require.NoError(b, err, "bad fixture hex")
	resp, err := tarantool.DecodeBaseResponse(tarantool.Header{}, bytes.NewReader(body))
	require.NoError(b, err, "DecodeBaseResponse failed")
	for b.Loop() {
		var res dlm.AcquireResult
		err := resp.DecodeTyped(&res)
		require.NoError(b, err)
	}
}
