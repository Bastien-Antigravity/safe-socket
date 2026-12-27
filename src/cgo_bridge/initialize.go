package cgo_bridge

// =============================================================================
// ESSENTIAL PROCESS:
// Manages opaque handle registration and object lifecycle for the CGO bridge,
// mapping strictly positive 32-bit integer handles to Go Socket and Connection
// instances across language barriers without signed-overflow wrap into -1.
//
// DATA FLOW:
// 1. Input: Arbitrary Go socket/connection objects.
// 2. Logic: Assigns thread-safe atomic positive handle IDs in Registry sync.Map.
// 3. Output: Strictly positive int32 handles passed across C ABI to polyglot callers.
//
// KEY PARAMETERS:
// - Register: Allocates and registers an opaque positive handle.
// - Unregister: Frees handle from memory registry.
// =============================================================================

/*
#include "helpers.h"
*/
import "C"

import (
	"sync"
	"sync/atomic"
)

var (
	Registry   sync.Map
	NextHandle atomic.Uint32
)

// -----------------------------------------------------------------------------

// Register stores a socket/connection and returns a strictly positive unique int32 handle.
func Register(val interface{}) int32 {
	for {
		handle := int32(NextHandle.Add(1) & 0x7fffffff)
		if handle <= 0 {
			continue
		}
		if _, loaded := Registry.LoadOrStore(handle, val); !loaded {
			return handle
		}
	}
}

// -----------------------------------------------------------------------------

// Get retrieves a value from the registry.
func Get(handle int32) (interface{}, bool) {
	return Registry.Load(handle)
}

// -----------------------------------------------------------------------------

// Unregister removes a handle from the registry.
func Unregister(handle int32) {
	Registry.Delete(handle)
}
