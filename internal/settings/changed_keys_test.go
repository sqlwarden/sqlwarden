package settings

import (
	"reflect"
	"testing"
)

// setEveryPatchField sets every pointer and Patch field of the struct v points
// to and returns how many it set.
func setEveryPatchField(t *testing.T, v any) int {
	t.Helper()
	set := 0
	for _, field := range reflect.ValueOf(v).Elem().Fields() {
		switch {
		case field.Kind() == reflect.Pointer:
			field.Set(reflect.New(field.Type().Elem()))
			set++
		case field.Kind() == reflect.Struct && field.FieldByName("Set").Kind() == reflect.Bool:
			field.FieldByName("Set").SetBool(true)
			set++
		}
	}
	return set
}

func TestInstanceChangedKeysCoverEveryField(t *testing.T) {
	var in UpdateInstanceInput
	want := setEveryPatchField(t, &in)
	if got := in.changedKeys(); len(got) != want {
		t.Fatalf("changedKeys names %d of %d patchable fields: %v", len(got), want, got)
	}
}

func TestOrgChangedKeysCoverEveryField(t *testing.T) {
	var in UpdateOrgInput
	want := setEveryPatchField(t, &in)
	if got := in.changedKeys(); len(got) != want {
		t.Fatalf("changedKeys names %d of %d patchable fields: %v", len(got), want, got)
	}
}
