package access

import (
	"context"
	"sync"
)

type operationKey struct{}

// operation holds the authorization facts one operation has loaded.
type operation struct {
	mu    sync.Mutex
	facts map[any]any
}

// BeginOperation returns a context under which permission checks load the
// account's memberships, the resource ancestry and the organization access rules once
// and share them. A grant removed after a fact was loaded is seen by the next
// operation. Only facts are shared, never decisions: binding expiry, the
// principal's Ceiling and OrgBinding, and policy decorators apply to every check.
//
// Call it at the start of one service operation and use the context for that
// operation only. Do not store it, hand it to a job, or use it after changing
// roles, bindings or memberships. It always starts empty, even when ctx already
// belongs to an operation.
func BeginOperation(ctx context.Context) context.Context {
	return context.WithValue(ctx, operationKey{}, &operation{facts: make(map[any]any)})
}

// withinOperation returns ctx when it belongs to an operation and otherwise
// begins one, for a single Requirer call that checks several permissions.
func withinOperation(ctx context.Context) context.Context {
	if operationFrom(ctx) != nil {
		return ctx
	}
	return BeginOperation(ctx)
}

func operationFrom(ctx context.Context) *operation {
	op, _ := ctx.Value(operationKey{}).(*operation)
	return op
}

func (o *operation) get(key any) (any, bool) {
	o.mu.Lock()
	defer o.mu.Unlock()
	fact, ok := o.facts[key]
	return fact, ok
}

func (o *operation) set(key, fact any) {
	o.mu.Lock()
	defer o.mu.Unlock()
	o.facts[key] = fact
}

// OperationFact returns the fact stored under key in the operation of ctx, or
// loads and stores it. Outside an operation it only loads. A failed load is not
// stored. The key must name everything the fact depends on, including the
// account when it does, and have a type private to its owner. Every caller of
// one key must use the same T. A policy decorator uses it for its own lookups.
func OperationFact[T any](ctx context.Context, key any, load func() (T, error)) (T, error) {
	op := operationFrom(ctx)
	if op == nil {
		return load()
	}
	if fact, ok := op.get(key); ok {
		return fact.(T), nil
	}
	fact, err := load()
	if err != nil {
		return fact, err
	}
	op.set(key, fact)
	return fact, nil
}

// StoreOperationFact stores a fact that OperationFact then returns for key. It
// lets PolicyEvaluator.Prefetch load the facts of many resources in one query.
// Outside an operation it does nothing.
func StoreOperationFact[T any](ctx context.Context, key any, fact T) {
	if op := operationFrom(ctx); op != nil {
		op.set(key, fact)
	}
}

// Keys of the facts an Enforcer stores in an operation. Each names the enforcer,
// so two of them never share facts.
type (
	principalsFact struct {
		enforcer         *Enforcer
		orgID, accountID int64
	}
	ancestryFact struct {
		enforcer     *Enforcer
		orgID        int64
		resourceType string
		resourceID   int64
	}
	policyFact struct {
		enforcer *Enforcer
		orgID    int64
	}
)
