package engine

import (
	"fmt"
	"sort"
	"sync"

	"github.com/sqlwarden/internal/engine/statement"
)

// Registration declares one engine: its identity plus a factory that returns a
// fresh, non-connected driver. The driver is the unit — call Connect on it for
// a database session, or assert capability interfaces directly for
// connectionless features (classification, parsing, …).
type Registration struct {
	ID          EngineID
	DisplayName string
	Dialect     Dialect
	New         func() Driver
}

var (
	registryMu sync.RWMutex
	registry   = map[EngineID]Registration{}
)

// Register installs an engine. Panics on empty id, nil factory, or duplicate id.
func Register(reg Registration) {
	if reg.ID == "" {
		panic("engine: Register called with empty id")
	}
	if reg.New == nil {
		panic(fmt.Sprintf("engine: Register %q called with nil New", reg.ID))
	}
	registryMu.Lock()
	defer registryMu.Unlock()
	if _, exists := registry[reg.ID]; exists {
		panic(fmt.Sprintf("engine: Register called twice for engine %q", reg.ID))
	}
	registry[reg.ID] = reg
}

// New returns a fresh, non-connected driver for the engine registered under
// name (alias-normalized: "postgresql" -> "postgres", etc.). Call Connect for a
// database session; assert capability interfaces for connectionless features.
func New(name string) (Driver, error) {
	registryMu.RLock()
	reg, ok := registry[EngineID(NormalizeName(name))]
	registryMu.RUnlock()
	if !ok {
		return nil, fmt.Errorf("%w: %q", ErrUnknownEngine, name)
	}
	return reg.New(), nil
}

// StatementGenerator returns the statement generator of the engine registered
// under name. Generation is pure, so it uses an unconnected driver instance.
func StatementGenerator(name string) (statement.Generator, bool) {
	d, err := New(name)
	if err != nil {
		return nil, false
	}
	g, ok := d.(statement.Generator)
	return g, ok
}

// Describe returns the static capability report for one engine.
func Describe(name string) (CapabilitySet, bool) {
	registryMu.RLock()
	reg, ok := registry[EngineID(NormalizeName(name))]
	registryMu.RUnlock()
	if !ok {
		return CapabilitySet{}, false
	}
	return capabilityReport(reg), true
}

// Engines returns the static capability report for every registered engine,
// sorted by id for stable output.
func Engines() []CapabilitySet {
	registryMu.RLock()
	regs := make([]Registration, 0, len(registry))
	for _, reg := range registry {
		regs = append(regs, reg)
	}
	registryMu.RUnlock()
	sort.Slice(regs, func(i, j int) bool { return regs[i].ID < regs[j].ID })

	out := make([]CapabilitySet, 0, len(regs))
	for _, reg := range regs {
		out = append(out, capabilityReport(reg))
	}
	return out
}
