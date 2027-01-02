package connection

import (
	"context"
	"fmt"
	"runtime/debug"
	"sync/atomic"
)

// The states of a call. It moves from waiting to started, and ends in one of the
// others.
const (
	callWaiting   int32 = iota // nothing has reached the target yet
	callStarted                // the target can be working on it
	callFinished               // the work returned
	callPrevented              // its caller left, and it must not start any more
	callAbandoned              // its caller left while it ran
)

// call is one piece of work that Detached runs. Its state decides who owns the
// outcome, so that the caller and the work never both act on it.
type call struct {
	state atomic.Int32
	// inTransaction reports that the transaction was open before the work
	// started. It may be read once state was seen as callStarted.
	inTransaction bool
}

type callKey struct{}

// start marks the work of ctx as started, just before it first uses the target.
// It reports false when the caller has left; the work must then return without
// touching the target.
func start(ctx context.Context, inTransaction bool) bool {
	c, ok := ctx.Value(callKey{}).(*call)
	if !ok || c.state.Load() == callStarted {
		return true
	}
	c.inTransaction = inTransaction
	return c.state.CompareAndSwap(callWaiting, callStarted)
}

type outcome[T any] struct {
	value    T
	err      error
	panicked any
}

// Detached runs work, which uses the session, and returns its result. For a
// driver that cannot interrupt a statement (no cancel.StatementCanceler) it
// returns early when ctx is done or the session starts to close, because the
// driver can go on for minutes:
//
//   - Work that had started is abandoned. The error matches ErrStopUnconfirmed,
//     and the caller must remove the session, whose state is unknown.
//   - Work that had not started never will. The error matches ErrNotStarted, or
//     ErrSessionClosed when the session is closing, and the session is not
//     affected.
//
// Abandoned work runs on: only its own goroutine and the session may use what it
// touches, and its result is dropped. The session ends after its last call.
func Detached[T any](ctx context.Context, s *Session, work func(ctx context.Context) (T, error)) (T, error) {
	if s.CancelsStatements() && !s.agentNative {
		return work(ctx)
	}
	var none T
	closing, ok := s.enterCall()
	if !ok {
		return none, ErrSessionClosed
	}
	c := &call{}
	ended := make(chan outcome[T], 1)
	go func() {
		defer s.calls.Done()
		var out outcome[T]
		defer func() {
			if v := recover(); v != nil {
				out.panicked = fmt.Sprintf("%v\n%s", v, debug.Stack())
			}
			if c.state.Swap(callFinished) == callAbandoned && out.panicked != nil {
				s.abandonedPanic.Store(&out.panicked)
			}
			ended <- out
		}()
		out.value, out.err = work(context.WithValue(ctx, callKey{}, c))
	}()

	select {
	case out := <-ended:
		return out.result()
	case <-ctx.Done():
	case <-closing:
	}
	if c.state.CompareAndSwap(callWaiting, callPrevented) {
		if s.Ended() {
			return none, ErrSessionClosed
		}
		return none, notStarted(ctx)
	}
	if !c.state.CompareAndSwap(callStarted, callAbandoned) {
		return (<-ended).result()
	}
	cause := context.Cause(ctx)
	if cause == nil {
		cause = ErrStatementCanceled
	}
	err := fmt.Errorf("%w: %w", ErrStopUnconfirmed, cause)
	if c.inTransaction {
		err = &InterruptedError{Err: err, TransactionEnded: true}
	}
	return none, err
}

// result panics in the goroutine of the caller when the work panicked.
func (o outcome[T]) result() (T, error) {
	if o.panicked != nil {
		panic(o.panicked)
	}
	return o.value, o.err
}

// enterCall registers a call, so that the session does not end before it, and
// returns a channel that is closed when the session starts to close. It reports
// false when that has already happened.
func (s *Session) enterCall() (closing <-chan struct{}, ok bool) {
	s.runningMu.Lock()
	defer s.runningMu.Unlock()
	if s.ending.Load() {
		return nil, false
	}
	if s.closing == nil {
		s.closing = make(chan struct{})
	}
	s.calls.Add(1)
	return s.closing, true
}
