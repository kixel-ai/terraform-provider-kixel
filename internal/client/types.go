package client

import "encoding/json"

//go:generate go -C ../../tools run ./wire

// Patch represents a merge-patch member. The zero value is omitted by
// omitzero. Set a nil pointer to clear a value, or a non-nil pointer to
// send it, including false, 0 and "".
type Patch[T any] struct {
	value *T
	set   bool
}

func Set[T any](value T) Patch[T] { return SetPtr(&value) }

func SetPtr[T any](value *T) Patch[T] { return Patch[T]{value: value, set: true} }

func (p Patch[T]) IsZero() bool { return !p.set }

func (p Patch[T]) MarshalJSON() ([]byte, error) { return json.Marshal(p.value) }
