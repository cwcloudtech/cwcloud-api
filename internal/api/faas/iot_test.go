package faas

import (
	"testing"

	"cwcloud-api/internal/py"
)

// An administrator who doesn't give the owner doesn't take the object type from its owner.
func TestObjectTypeKeepsOwner(t *testing.T) {
	if owner, ok := objectTypeChanges(py.Dict{}, py.Dict{"user_id": nil}["user_id"])["user_id"]; ok {
		t.Errorf("the owner is replaced by %v", owner)
	}
	if owner := objectTypeChanges(py.Dict{}, int64(11))["user_id"]; owner != int64(11) {
		t.Errorf("the owner is %v instead of 11", owner)
	}
}
