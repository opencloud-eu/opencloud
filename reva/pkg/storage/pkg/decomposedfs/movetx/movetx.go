// Copyright 2026 OpenCloud GmbH <mail@opencloud.eu>
// SPDX-License-Identifier: Apache-2.0

// Package movetx moves a node within a space or into another space of the same storage as one
// transaction: either the move completes, or the storage is left as it was before, also when
// the process stops in the middle of it.
package movetx

import "errors"

// Hook is called before each step of a move runs, with the number of the step, counted from 0,
// and its name. If it returns an error, the step does not run and the move fails with that
// error. It exists for tests, to make a move fail at every one of its steps.
type Hook func(step int, name string) error

// ErrSimulatedCrash, returned by a Hook, stops the move where it is, without undoing the steps
// that ran before, as if the process had stopped. Recovery has to clean up when the storage
// starts again.
var ErrSimulatedCrash = errors.New("movetx: simulated crash")

// HookSetter is implemented by the trees that move nodes with a transaction.
type HookSetter interface {
	SetMoveHook(h Hook)
}
