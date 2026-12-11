package dlm_test

import (
	"bytes"
	"encoding/hex"
	"testing"
	"time"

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
		if err := req.Body(nil, enc); err != nil {
			b.Fatal(err)
		}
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
		if err := req.Body(nil, enc); err != nil {
			b.Fatal(err)
		}
	}
}

func BenchmarkAcquireResultDecodeTyped(b *testing.B) {
	b.ReportAllocs()
	body, err := hex.DecodeString("81309181a5746f6b656ea26d65")
	if err != nil {
		b.Fatalf("bad fixture hex: %v", err)
	}
	resp, err := tarantool.DecodeBaseResponse(tarantool.Header{}, bytes.NewReader(body))
	if err != nil {
		b.Fatalf("DecodeBaseResponse failed: %v", err)
	}
	for b.Loop() {
		var res dlm.AcquireResult
		if err := resp.DecodeTyped(&res); err != nil {
			b.Fatal(err)
		}
	}
}
