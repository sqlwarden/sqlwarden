// Package completion coordinates connectionless SQL completion engines.
package completion

import (
	"context"
	"errors"
	"sync"
	"time"

	"github.com/sqlwarden/internal/engine"
	enginecompletion "github.com/sqlwarden/internal/engine/completion"
)

var ErrUnsupported = errors.New("SQL completion is not supported for this driver")

// Coordinator reuses one connectionless engine per dialect.
type Coordinator struct {
	mu        sync.Mutex
	engines   map[string]enginecompletion.Completer
	budget    time.Duration
	maxRounds int
}

func NewCoordinator() *Coordinator {
	return &Coordinator{
		engines:   make(map[string]enginecompletion.Completer),
		budget:    1500 * time.Millisecond,
		maxRounds: 4,
	}
}

func (c *Coordinator) Complete(ctx context.Context, driver string, req enginecompletion.Request) (enginecompletion.Result, error) {
	engine, err := c.engine(driver)
	if err != nil {
		return enginecompletion.Result{}, err
	}
	return engine.Complete(ctx, req)
}

func (c *Coordinator) Vocabulary(driver string) (enginecompletion.Vocabulary, error) {
	engine, err := c.engine(driver)
	if err != nil {
		return enginecompletion.Vocabulary{}, err
	}
	provider, ok := engine.(enginecompletion.VocabularyProvider)
	if !ok {
		return enginecompletion.Vocabulary{}, ErrUnsupported
	}
	return provider.CompletionVocabulary(), nil
}

func (c *Coordinator) engine(driver string) (enginecompletion.Completer, error) {
	normalized := engine.NormalizeName(driver)
	c.mu.Lock()
	defer c.mu.Unlock()
	if engine, ok := c.engines[normalized]; ok {
		return engine, nil
	}
	raw, err := engine.New(normalized)
	if err != nil {
		return nil, err
	}
	engine, ok := raw.(enginecompletion.Completer)
	if !ok {
		return nil, ErrUnsupported
	}
	c.engines[normalized] = engine
	return engine, nil
}
