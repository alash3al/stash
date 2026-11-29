package brain

import "encoding/json"

// MarshalRecallJSON encodes recall output for CLI/MCP consumers.
// legacyFormat=true marshals the pre-v2 bare results array; otherwise the v2
// object carries trust metadata (duplicates_collapsed, below_threshold).
func MarshalRecallJSON(resp RecallResponse, legacyFormat bool) ([]byte, error) {
	if legacyFormat {
		if resp.Results == nil {
			return []byte("[]"), nil
		}
		return json.Marshal(resp.Results)
	}
	return json.Marshal(resp)
}