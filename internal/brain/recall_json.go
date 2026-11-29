package brain

import "encoding/json"

// MarshalRecallJSON encodes recall output for CLI/MCP consumers. The default
// (v2Format=false) is the pre-v1.0 bare results array for existing fleet tools.
// Pass v2Format=true for the trust metadata object.
func MarshalRecallJSON(resp RecallResponse, v2Format bool) ([]byte, error) {
	if !v2Format {
		if resp.Results == nil {
			return []byte("[]"), nil
		}
		return json.Marshal(resp.Results)
	}
	return json.Marshal(resp)
}
