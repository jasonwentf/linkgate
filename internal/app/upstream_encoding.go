package app

import (
	"encoding/json"

	"gopkg.in/yaml.v3"
)

// The default YAML decoder preserves nil versus empty slices and inherits
// KnownFields from the caller. Only encoding needs special handling.
func (u UpstreamConfig) MarshalYAML() (any, error) {
	type plain UpstreamConfig
	if u.FailureStatuses == nil || len(u.FailureStatuses) > 0 {
		return plain(u), nil
	}
	var node yaml.Node
	if err := node.Encode(plain(u)); err != nil {
		return nil, err
	}
	node.Content = append(node.Content,
		&yaml.Node{Kind: yaml.ScalarNode, Tag: "!!str", Value: "failure_statuses"},
		&yaml.Node{Kind: yaml.SequenceNode, Tag: "!!seq"},
	)
	return &node, nil
}

func (u *UpstreamConfig) UnmarshalJSON(data []byte) error {
	// A custom unmarshaller does not inherit the outer decoder's strict mode.
	if err := validateJSONValue(upstreamSchema, data, ""); err != nil {
		return err
	}
	type plain UpstreamConfig
	var decoded plain
	if err := json.Unmarshal(data, &decoded); err != nil {
		return err
	}
	*u = UpstreamConfig(decoded)
	return nil
}

func (u UpstreamConfig) MarshalJSON() ([]byte, error) {
	type plain UpstreamConfig
	var statuses *[]int
	if u.FailureStatuses != nil {
		statuses = &u.FailureStatuses
	}
	return json.Marshal(struct {
		plain
		FailureStatuses *[]int `json:"failure_statuses,omitempty"`
	}{plain(u), statuses})
}
