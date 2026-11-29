package brain

import (
	"encoding/json"
	"testing"
)

func TestMarshalRecallJSONLegacyDefaultAndV2OptIn(t *testing.T) {
	resp := RecallResponse{
		Results:             []RecallResult{{ID: 1, Content: "hit"}},
		DuplicatesCollapsed: 2,
		BelowThreshold:      true,
	}
	legacy, err := MarshalRecallJSON(resp, false)
	if err != nil {
		t.Fatal(err)
	}
	var arr []RecallResult
	if err := json.Unmarshal(legacy, &arr); err != nil {
		t.Fatalf("default must marshal bare array, got %s: %v", legacy, err)
	}
	if len(arr) != 1 || arr[0].ID != 1 {
		t.Fatalf("default array mismatch: %+v", arr)
	}

	v2, err := MarshalRecallJSON(resp, true)
	if err != nil {
		t.Fatal(err)
	}
	var obj RecallResponse
	if err := json.Unmarshal(v2, &obj); err != nil {
		t.Fatalf("v2 object mismatch: %v", err)
	}
	if obj.DuplicatesCollapsed != 2 || !obj.BelowThreshold || len(obj.Results) != 1 {
		t.Fatalf("v2 metadata missing: %+v", obj)
	}
}

func TestMarshalRecallJSONNilResultsDefaultEmptyArray(t *testing.T) {
	b, err := MarshalRecallJSON(RecallResponse{}, false)
	if err != nil {
		t.Fatal(err)
	}
	if string(b) != "[]" {
		t.Fatalf("nil results default to [], got %s", b)
	}
}
