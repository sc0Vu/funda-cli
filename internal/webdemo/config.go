package webdemo

import (
	"encoding/json"
	"strings"

	"github.com/sc0vu/funda-cli/internal/model"
	"sigs.k8s.io/yaml"
)

// result is what the editor helpers return to JavaScript, as JSON.
type result struct {
	Value any    `json:"value,omitempty"`
	Error string `json:"error,omitempty"`
}

func encode(v any, err error) string {
	r := result{Value: v}
	if err != nil {
		r = result{Error: err.Error()}
	}
	b, _ := json.Marshal(r)
	return string(b)
}

// ConfigToJSON converts a monitor config in YAML (or JSON, a subset) to
// JSON for the watch editor, the way monitor.Load reads YAML.
func ConfigToJSON(text string) string {
	b, err := yaml.YAMLToJSON([]byte(text))
	if err != nil {
		return encode(nil, err)
	}
	var v any
	if err := json.Unmarshal(b, &v); err != nil {
		return encode(nil, err)
	}
	return encode(v, nil)
}

// Postcodes parses a watch's postcodes, comma separated, with the CLI's
// rules (prefixes and LO-HI ranges), returning the normalized list.
func Postcodes(text string) string {
	codes, err := model.ParsePostcodes(strings.TrimSpace(text))
	if codes == nil {
		codes = []string{}
	}
	return encode(codes, err)
}
