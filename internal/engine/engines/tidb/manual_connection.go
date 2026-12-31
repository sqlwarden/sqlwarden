package tidb

import (
	"context"
	"errors"
	"net"
	"sync"
	"time"
)

const manualControlTimeout = 5 * time.Second

// manualConnection owns the single socket used by a managed transaction. mu
// protects socket ownership from the cancellation callback, not SQL execution.
type manualConnection struct {
	mu      sync.Mutex
	conn    net.Conn
	lost    bool
	id      uint64
	startTS uint64
}

func (m *manualConnection) dial(ctx context.Context, network, address string) (net.Conn, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.lost || m.conn != nil {
		return nil, errManualState
	}
	conn, err := (&net.Dialer{}).DialContext(ctx, network, address)
	if err != nil {
		return nil, err
	}
	m.conn = conn
	return conn, nil
}

func (m *manualConnection) discard() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.lost = true
	if m.conn != nil {
		_ = m.conn.Close()
		m.conn = nil
	}
}

// control bounds transaction control even when database/sql does not pass a
// context to the wire operation (Commit and Rollback).
func (m *manualConnection) control(ctx context.Context, op func(context.Context) error) error {
	ctx, cancel := context.WithTimeout(ctx, manualControlTimeout)
	defer cancel()
	done := make(chan struct{})
	stop := context.AfterFunc(ctx, func() {
		m.discard()
		close(done)
	})
	err := op(ctx)
	if !stop() {
		<-done
	}
	if ctx.Err() != nil {
		return errors.Join(errManualState, ctx.Err())
	}
	return err
}
