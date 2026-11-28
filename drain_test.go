package notifier_test

import (
	"context"
	"errors"
	"io"
	"testing"

	notifier "github.com/ota-fayz/refurbed-notifier"
)

// scriptedReader returns its steps in order, one per Read; then it reports
// any further Read as a test failure.
type scriptedReader struct {
	t     *testing.T
	steps []readStep
	calls int
}

type readStep struct {
	n   int
	err error
}

func (r *scriptedReader) Read(p []byte) (int, error) {
	if r.calls >= len(r.steps) {
		r.t.Errorf("Read called %d times, script has %d steps", r.calls+1, len(r.steps))
		return 0, io.EOF
	}
	s := r.steps[r.calls]
	r.calls++
	if s.n > len(p) {
		r.t.Fatalf("step %d returns %d bytes but Read was given only %d", r.calls, s.n, len(p))
	}
	for i := range s.n {
		p[i] = 'b'
	}
	return s.n, s.err
}

// LIB-B3 (§5.10): a Read that reaches exactly L together with a non-EOF
// error completes the drain: (L, nil), no further Read, classified by status.
func TestDrain_ErrorAtLimitCompletesDrain(t *testing.T) {
	errReset := errors.New("reset after L")
	scratch := make([]byte, notifier.DrainScratchSize)
	t.Run("L", func(t *testing.T) {
		var steps []readStep
		for range notifier.ResponseDrainLimit/notifier.DrainScratchSize - 1 {
			steps = append(steps, readStep{notifier.DrainScratchSize, nil})
		}
		steps = append(steps, readStep{notifier.DrainScratchSize, errReset}) // reaches L exactly
		r := &scriptedReader{t: t, steps: steps}
		n, err := notifier.Drain(r, scratch, notifier.ResponseDrainLimit)
		if n != notifier.ResponseDrainLimit || err != nil {
			t.Fatalf("Drain = (%d, %v), want (%d, nil)", n, err, notifier.ResponseDrainLimit)
		}
	})
	t.Run("small limit", func(t *testing.T) {
		r := &scriptedReader{t: t, steps: []readStep{{4, nil}, {3, nil}, {3, errReset}}}
		n, err := notifier.Drain(r, scratch, 10)
		if n != 10 || err != nil {
			t.Fatalf("Drain = (%d, %v), want (10, nil)", n, err)
		}
	})
	ctx := context.Background()
	if err := notifier.Classify(ctx, 200, nil); err != nil {
		t.Errorf("Classify(200, nil) = %v, want delivered", err)
	}
	var se *notifier.HTTPStatusError
	if err := notifier.Classify(ctx, 503, nil); !errors.As(err, &se) || se.StatusCode != 503 {
		t.Errorf("Classify(503, nil) = %v, want *HTTPStatusError{503}", err)
	}
}

// LIB-B4 (§5.10): an error returned with n > 0 while total < L ends the
// drain with that error, which classify turns into category 2 for any status.
func TestDrain_ErrorBeforeLimitIsCat2(t *testing.T) {
	errReset := errors.New("connection reset")
	scratch := make([]byte, notifier.DrainScratchSize)
	for name, steps := range map[string][]readStep{
		"first read": {{100, errReset}},
		"later read": {{notifier.DrainScratchSize, nil}, {50, nil}, {7, errReset}},
	} {
		t.Run(name, func(t *testing.T) {
			wantTotal := int64(0)
			for _, s := range steps {
				wantTotal += int64(s.n)
			}
			r := &scriptedReader{t: t, steps: steps}
			n, err := notifier.Drain(r, scratch, notifier.ResponseDrainLimit)
			if n != wantTotal || !errors.Is(err, errReset) {
				t.Fatalf("Drain = (%d, %v), want (%d, errReset)", n, err, wantTotal)
			}
			for _, status := range []int{200, 503} {
				cause := notifier.Classify(context.Background(), status, err)
				if !isCategory2(cause) || !errors.Is(cause, errReset) {
					t.Errorf("Classify(%d, err) = %v, want a category-2 error matching errReset", status, cause)
				}
			}
		})
	}
}

// countingReader serves bytes without end and counts them. Past stopAfter
// bytes it reports EOF, so a Drain that ignores its limit fails the test
// instead of looping forever.
type countingReader struct {
	served    int64
	stopAfter int64
}

func (r *countingReader) Read(p []byte) (int, error) {
	if r.served > r.stopAfter {
		return 0, io.EOF
	}
	r.served += int64(len(p))
	return len(p), nil
}

// LIB-B3: against an endless reader, Drain reads exactly L bytes in total
// (each Read asks for no more than is left before L) and returns (L, nil).
func TestDrain_ReadsAtMostL(t *testing.T) {
	for _, limit := range []int64{1, 10, notifier.DrainScratchSize, notifier.DrainScratchSize + 1, notifier.ResponseDrainLimit} {
		r := &countingReader{stopAfter: 4 * limit}
		n, err := notifier.Drain(r, make([]byte, notifier.DrainScratchSize), limit)
		if n != limit || err != nil {
			t.Errorf("limit %d: Drain = (%d, %v), want (%d, nil)", limit, n, err, limit)
		}
		if r.served != limit {
			t.Errorf("limit %d: reader served %d bytes, want exactly %d", limit, r.served, limit)
		}
	}
}
