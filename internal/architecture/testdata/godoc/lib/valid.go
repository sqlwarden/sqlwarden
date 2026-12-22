// Package lib holds the documentation rule fixtures. This file must produce no
// finding.
package lib

import (
	"errors"
	"io"
)

// Limits that share one group comment.
const (
	MaxSmall = 1
	MaxLarge = 2
)

const (
	// ModeRead opens for reading.
	ModeRead = "read"
	// ModeWrite opens for writing.
	ModeWrite = "write"
)

type (
	// Size counts bytes.
	Size int64
	// Label names a size.
	Label string
)

// Store keeps values. It embeds [io.Closer], whose method needs no comment
// here because it is documented where it is declared.
type Store interface {
	io.Closer
	// Get returns the value under key.
	Get(key string) (string, error)
}

// A Reader starts its comment with an article.
type Reader struct{}

// Close releases the reader.
func (Reader) Close() error { return nil }

// Writer writes values.
type Writer struct{}

// Close flushes the writer.
func (Writer) Close() error { return nil }

type private struct{}

// Close is documented although its receiver is private.
func (private) Close() error { return nil }

func (private) hidden() {}

// NewPrivate returns a value of a private type through an interface.
func NewPrivate() io.Closer {
	p := private{}
	p.hidden()
	return p
}

// Failure is an error. Its methods implement the contracts of package errors,
// so they need no comment.
type Failure struct{}

func (Failure) Error() string { return "failure" }

func (Failure) Unwrap() error { return errors.ErrUnsupported }
