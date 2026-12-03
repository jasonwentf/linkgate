package app

import (
	"encoding/json"
	"fmt"

	"gopkg.in/yaml.v3"
)

// Keep custom YAML decoding on the scalar list so the enclosing upstream and
// probe objects still inherit KnownFields from the caller.
type failureStatuses []int

func (s *failureStatuses) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind == yaml.SequenceNode {
		for i, elem := range node.Content {
			if elem.ShortTag() == "!!null" {
				return fmt.Errorf("line %d: %w", elem.Line, nullFailureStatus(i))
			}
		}
	}
	return node.Decode((*[]int)(s))
}

func (s *failureStatuses) UnmarshalJSON(data []byte) error {
	var values []*int
	if err := json.Unmarshal(data, &values); err != nil {
		return err
	}
	if values == nil {
		*s = nil
		return nil
	}
	codes := make(failureStatuses, len(values))
	for i, value := range values {
		if value == nil {
			return nullFailureStatus(i)
		}
		codes[i] = *value
	}
	*s = codes
	return nil
}

func nullFailureStatus(i int) error {
	return fmt.Errorf("failure_statuses[%d] 不能为 null；恢复继承请将整个字段设为 null", i)
}

// The default YAML encoder would omit an explicit empty list.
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
	var statuses *failureStatuses
	if u.FailureStatuses != nil {
		statuses = &u.FailureStatuses
	}
	return json.Marshal(struct {
		plain
		FailureStatuses *failureStatuses `json:"failure_statuses,omitempty"`
	}{plain(u), statuses})
}
