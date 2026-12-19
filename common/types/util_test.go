// Copyright 2022 Google LLC
//
// Licensed under the Apache License, Version 2.0 (the "License");
// you may not use this file except in compliance with the License.
// You may obtain a copy of the License at
//
//      http://www.apache.org/licenses/LICENSE-2.0
//
// Unless required by applicable law or agreed to in writing, software
// distributed under the License is distributed on an "AS IS" BASIS,
// WITHOUT WARRANTIES OR CONDITIONS OF ANY KIND, either express or implied.
// See the License for the specific language governing permissions and
// limitations under the License.

package types

import (
	"errors"
	"math"
	"sync"
	"testing"
)

func TestSafeUint32Helpers(t *testing.T) {
	// safeAddUint32
	if got := safeAddUint32(10, 20); got != 30 {
		t.Errorf("safeAddUint32(10, 20) got %d, want 30", got)
	}
	if got := safeAddUint32(math.MaxUint32-5, 10); got != math.MaxUint32 {
		t.Errorf("safeAddUint32(overflow) got %d, want MaxUint32", got)
	}

	// safeUint32FromInt
	if got := safeUint32FromInt(42); got != 42 {
		t.Errorf("safeUint32FromInt(42) got %d, want 42", got)
	}
	if got := safeUint32FromInt(-1); got != math.MaxUint32 {
		t.Errorf("safeUint32FromInt(-1) got %d, want MaxUint32", got)
	}
	if got := safeUint32FromInt(int(uint64(math.MaxUint32) + 100)); got != math.MaxUint32 {
		t.Errorf("safeUint32FromInt(overflow) got %d, want MaxUint32", got)
	}

	// safeUint32FromBoxedInt
	if got := safeUint32FromBoxedInt(Int(42)); got != 42 {
		t.Errorf("safeUint32FromBoxedInt(42) got %d, want 42", got)
	}
	if got := safeUint32FromBoxedInt(Int(-1)); got != math.MaxUint32 {
		t.Errorf("safeUint32FromBoxedInt(-1) got %d, want MaxUint32", got)
	}
	if got := safeUint32FromBoxedInt(Int(int64(math.MaxUint32) + 100)); got != math.MaxUint32 {
		t.Errorf("safeUint32FromBoxedInt(overflow) got %d, want MaxUint32", got)
	}
}

func TestLabelErrNodeImmutable(t *testing.T) {
	sentinels := []struct {
		name string
		err  *Err
	}{
		{name: "no_such_overload_singleton", err: NoSuchOverloadErr().(*Err)},
		{name: "timestamp_overflow_singleton", err: celErrTimestampOverflow},
		{name: "caller_shared_new_err", err: NewErr("shared error").(*Err)},
		{name: "caller_shared_wrap_err", err: WrapErr(NewErrFromString("wrapped").(*Err)).(*Err)},
	}
	for _, tc := range sentinels {
		t.Run(tc.name, func(t *testing.T) {
			if tc.err.NodeID() != 0 {
				t.Fatalf("initial NodeID() = %d, want 0", tc.err.NodeID())
			}
			var wg sync.WaitGroup
			for i := int64(1); i <= 16; i++ {
				wg.Add(1)
				go func(id int64) {
					defer wg.Done()
					for range 100 {
						labeled := LabelErrNode(id, tc.err).(*Err)
						if labeled.NodeID() != id {
							t.Errorf("LabelErrNode(%d) got NodeID %d", id, labeled.NodeID())
						}
						if labeled == tc.err {
							t.Errorf("LabelErrNode(%d) returned original error pointer", id)
						}
						// Re-labeling an already labeled error returns it unchanged without copying.
						relabeled := LabelErrNode(id+1000, labeled).(*Err)
						if relabeled != labeled || relabeled.NodeID() != id {
							t.Errorf("re-labeling got (%p, %d), want (%p, %d)", relabeled, relabeled.NodeID(), labeled, id)
						}
					}
				}(i)
			}
			wg.Wait()

			if tc.err.NodeID() != 0 {
				t.Errorf("shared error mutated: NodeID() = %d, want 0", tc.err.NodeID())
			}
			if got := LabelErrNode(0, tc.err); got != tc.err {
				t.Errorf("LabelErrNode(0, err) should return original error unaltered")
			}
		})
	}

	t.Run("nil_error", func(t *testing.T) {
		var nilErr *Err
		if got := LabelErrNode(1, nilErr); got != nilErr {
			t.Errorf("LabelErrNode(1, (*Err)(nil)) = %v, want typed nil", got)
		}
	})

	t.Run("same_node_id_unchanged", func(t *testing.T) {
		labeled := NewErrWithNodeID(42, "boom")
		if got := LabelErrNode(42, labeled); got != labeled {
			t.Errorf("LabelErrNode(42, labeled) returned a copy, want original error")
		}
	})
}

func TestWrapErrWithNodeID(t *testing.T) {
	base := errors.New("boom")
	wrapped := WrapErrWithNodeID(7, base).(*Err)
	if wrapped.NodeID() != 7 {
		t.Errorf("WrapErrWithNodeID(7, base).NodeID() = %d, want 7", wrapped.NodeID())
	}
	if !errors.Is(wrapped, base) || wrapped.Unwrap() != base {
		t.Errorf("WrapErrWithNodeID(7, base).Unwrap() = %v, want %v", wrapped.Unwrap(), base)
	}

	unlabeled := NewErrFromString("shared").(*Err)
	labeled := WrapErrWithNodeID(9, unlabeled).(*Err)
	if labeled == unlabeled || labeled.NodeID() != 9 || unlabeled.NodeID() != 0 {
		t.Errorf("WrapErrWithNodeID(9, unlabeled) = (%p, %d), orig id = %d; want copy with id 9 and orig id 0",
			labeled, labeled.NodeID(), unlabeled.NodeID())
	}
	if got := WrapErrWithNodeID(0, unlabeled); got != unlabeled {
		t.Errorf("WrapErrWithNodeID(0, unlabeled) returned a copy, want original error")
	}
	if got := WrapErrWithNodeID(99, labeled); got != labeled {
		t.Errorf("WrapErrWithNodeID(99, labeled) returned a copy, want original labeled error")
	}

	var nilErr *Err
	if got := WrapErrWithNodeID(1, nilErr); got != nilErr {
		t.Errorf("WrapErrWithNodeID(1, (*Err)(nil)) = %v, want typed nil", got)
	}
}

func BenchmarkIsUnknownOrError(b *testing.B) {
	err := NewErr("test")
	unk := &Unknown{}
	for b.Loop() {
		if !(IsUnknownOrError(unk) && IsUnknownOrError(err) && !IsUnknownOrError(IntOne)) {
			b.Fatal("IsUnknownOrError() provided an incorrect result.")
		}
	}
}
