// Copyright (C) 2026 Storj Labs, Inc.
// See LICENSE for copying information.

package ranger

import (
	"context"
	"errors"
	"io"
	"sync/atomic"
	"testing"
	"testing/synctest"
)

// openCounter is a Ranger that counts how often it is opened.
type openCounter struct {
	Ranger
	opened atomic.Int32
}

func (o *openCounter) Range(ctx context.Context, offset, length int64) (io.ReadCloser, error) {
	o.opened.Add(1)
	return o.Ranger.Range(ctx, offset, length)
}

// The next range opens in the background once fewer than
// PrefetchWhenBytesRemaining bytes of the current one are left, and only
// with Prefetch.
func TestConcatPrefetchesNextRange(t *testing.T) {
	for _, prefetch := range []bool{false, true} {
		synctest.Test(t, func(t *testing.T) {
			next := &openCounter{Ranger: ByteRanger([]byte("ijkl"))}
			rr := ConcatWithOpts(ConcatOpts{Prefetch: prefetch, PrefetchWhenBytesRemaining: 4}, ByteRanger([]byte("abcdefgh")), next)
			r, err := rr.Range(context.Background(), 0, rr.Size())
			if err != nil {
				t.Fatal(err)
			}
			defer func() { _ = r.Close() }()

			buf := make([]byte, 5)
			if _, err := io.ReadFull(r, buf); err != nil {
				t.Fatal(err)
			}
			synctest.Wait() // 3 bytes are left, below the threshold
			if opened := next.opened.Load() == 1; opened != prefetch {
				t.Fatalf("prefetch %v: next range opened %v before it was needed", prefetch, opened)
			}

			rest, err := io.ReadAll(r)
			if err != nil {
				t.Fatal(err)
			}
			if string(buf)+string(rest) != "abcdefghijkl" {
				t.Fatalf("read %q", string(buf)+string(rest))
			}
			if n := next.opened.Load(); n != 1 {
				t.Fatalf("next range opened %d times", n)
			}
		})
	}
}

// failingRanger fails to open.
type failingRanger struct{ size int64 }

var errOpen = errors.New("open failed")

func (f failingRanger) Size() int64 { return f.size }
func (f failingRanger) Range(ctx context.Context, offset, length int64) (io.ReadCloser, error) {
	return nil, errOpen
}

// A range that fails to open keeps failing later Reads instead of ending
// the stream early, and a failed prefetch doesn't fail Close.
func TestConcatPrefetchOpenFailure(t *testing.T) {
	opts := ConcatOpts{Prefetch: true, PrefetchWhenBytesRemaining: 4}

	rr := ConcatWithOpts(opts, ByteRanger([]byte("abcd")), failingRanger{4}, ByteRanger([]byte("ijkl")))
	r, err := rr.Range(context.Background(), 0, rr.Size())
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.ReadAll(r); !errors.Is(err, errOpen) {
		t.Fatalf("got %v, want %v", err, errOpen)
	}
	if _, err := r.Read(make([]byte, 1)); !errors.Is(err, errOpen) {
		t.Fatalf("retried Read: got %v, want %v", err, errOpen)
	}
	_ = r.Close()

	synctest.Test(t, func(t *testing.T) {
		rr := ConcatWithOpts(opts, ByteRanger([]byte("abcdefgh")), failingRanger{4})
		r, err := rr.Range(context.Background(), 0, rr.Size())
		if err != nil {
			t.Fatal(err)
		}
		if _, err := io.ReadFull(r, make([]byte, 5)); err != nil {
			t.Fatal(err)
		}
		synctest.Wait() // prefetch has failed
		if err := r.Close(); err != nil {
			t.Fatalf("Close: %v", err)
		}
	})
}
