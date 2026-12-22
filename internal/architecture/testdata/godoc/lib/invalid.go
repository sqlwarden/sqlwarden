package lib

import "io"

const (
	GroupFirst  = 1
	GroupSecond = 2
)

type (
	GroupType int

	// Count is documented, unlike the other type of the group.
	Count int
)

type Embedding interface {
	io.Closer
	Get(key string) (string, error)
}

// First closes things.
type First struct{}

func (First) Close() error { return nil }

// Second closes things too.
type Second struct{}

func (Second) Close() error { return nil }

type secret struct{}

func (secret) Close() error { return nil }

// Returns a closer. The comment does not start with the name.
func WrongPrefix() io.Closer { return secret{} }

func Undocumented() {}

// Sink has methods whose names the linter exempts although they do not have the
// signature that the exemption is meant for.
type Sink struct{}

func (Sink) Write(line string) error { return nil }

func (Sink) Error(code string) {}
