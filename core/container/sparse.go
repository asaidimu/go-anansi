package container

import "fmt"

// SparseContainer is the minimal data surface required by the plan-driven
// validation engine. *DataContainer implements it directly with zero
// allocation overhead and no breaking changes to existing callers.
type SparseContainer interface {
	// Position returns the tri-state of a precomputed key in one lookup:
	//   ok == false          → NotSet (field never set)
	//   ok == true, idx < 0  → Explicit Null
	//   ok == true, idx >= 0 → HasValue (idx is an opaque handle)
	Position(key DataContainerKey) (idx int32, ok bool)

	// Typed scalar getters. Only called when the plan already knows the type
	// and only for values that need inspection (e.g. enums).
	GetInt(key DataContainerKey) (int64, bool, error)
	GetString(key DataContainerKey) (string, bool, error)
	GetBool(key DataContainerKey) (bool, bool, error)
	GetFloat(key DataContainerKey) (float64, bool, error)

	// Indexed array-of-object descent without allocating a []SparseContainer
	// slice. Children themselves implement SparseContainer.
	ArrayObjectLen(key DataContainerKey) (int, bool, error)
	ArrayObjectAt(key DataContainerKey, index int) (SparseContainer, error)
}

var _ SparseContainer = (*DataContainer)(nil)

// ArrayObjectLen returns the number of elements in the array-of-object slot
// at key without allocating a wrapper slice.
func (d *DataContainer) ArrayObjectLen(key DataContainerKey) (int, bool, error) {
	arr, ok, err := d.GetArrayObject(key)
	return len(arr), ok, err
}

// ArrayObjectAt returns the index-th child container as a SparseContainer.
// Returns untyped nil when the element pointer itself is nil.
func (d *DataContainer) ArrayObjectAt(key DataContainerKey, index int) (SparseContainer, error) {
	arr, ok, err := d.GetArrayObject(key)
	if err != nil {
		return nil, err
	}
	if !ok || index < 0 || index >= len(arr) {
		return nil, fmt.Errorf("array-object index %d out of range (len %d)", index, len(arr))
	}
	if arr[index] == nil {
		return nil, nil
	}
	return arr[index], nil
}
