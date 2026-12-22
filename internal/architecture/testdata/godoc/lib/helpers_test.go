package lib

import "testing"

func TestEntrypoint(t *testing.T) {}

func BenchmarkEntrypoint(b *testing.B) {}

func FuzzEntrypoint(f *testing.F) {}

func ExampleReader() {}

func UndocumentedHelper(t *testing.T) {}

// Checks something. The comment does not start with the name.
func WrongPrefixHelper(t *testing.T) {}

// DocumentedHelper is a helper with a comment.
func DocumentedHelper(t *testing.T) {}

type HelperType struct{}

func (HelperType) Close() error { return nil }

func (*HelperType) Reset() {}

var HelperValue = 1

// fakeStore only satisfies an interface that is documented elsewhere, so its
// methods need no comments.
type fakeStore struct{}

func (fakeStore) Get(key string) (string, error) { return "", nil }

func Testimony() {}
