package cli

import (
	"encoding/json"
	"reflect"
	"strings"
)

// decodeConfigFields retains only unknown keys. Known fields, including their
// case-insensitive JSON aliases, must not survive here: otherwise clearing an
// omitempty field (notably an auth token) could restore its previous value.
// Targets are method-free aliases of the three config structs below.
func decodeConfigFields(data []byte, target any) (map[string]json.RawMessage, error) {
	if err := json.Unmarshal(data, target); err != nil {
		return nil, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	typ := reflect.TypeOf(target).Elem()
	for i := 0; i < typ.NumField(); i++ {
		field := typ.Field(i)
		if !field.IsExported() {
			continue
		}
		// Mirror encoding/json: "-" skips the field, an empty name falls back
		// to the Go field name, and "-," names a literal "-" key.
		tag := field.Tag.Get("json")
		if tag == "-" {
			continue
		}
		name, _, _ := strings.Cut(tag, ",")
		if name == "" {
			name = field.Name
		}
		for key := range fields {
			if strings.EqualFold(key, name) {
				delete(fields, key)
			}
		}
	}
	if len(fields) == 0 {
		return nil, nil
	}
	return fields, nil
}

func encodeConfigFields(value any, unknown map[string]json.RawMessage) ([]byte, error) {
	data, err := json.Marshal(value)
	if err != nil || len(unknown) == 0 {
		return data, err
	}
	var fields map[string]json.RawMessage
	if err := json.Unmarshal(data, &fields); err != nil {
		return nil, err
	}
	for key, value := range unknown {
		fields[key] = value
	}
	return json.Marshal(fields)
}

func (cfg *CLIConfig) UnmarshalJSON(data []byte) error {
	type plain CLIConfig
	var value plain
	unknown, err := decodeConfigFields(data, &value)
	if err != nil {
		return err
	}
	value.unknownFields = unknown
	*cfg = CLIConfig(value)
	return nil
}

func (cfg CLIConfig) MarshalJSON() ([]byte, error) {
	type plain CLIConfig
	return encodeConfigFields(plain(cfg), cfg.unknownFields)
}

func (cfg *BackendOverrides) UnmarshalJSON(data []byte) error {
	type plain BackendOverrides
	var value plain
	unknown, err := decodeConfigFields(data, &value)
	if err != nil {
		return err
	}
	value.unknownFields = unknown
	*cfg = BackendOverrides(value)
	return nil
}

func (cfg BackendOverrides) MarshalJSON() ([]byte, error) {
	type plain BackendOverrides
	return encodeConfigFields(plain(cfg), cfg.unknownFields)
}

func (cfg *OpenClawOverride) UnmarshalJSON(data []byte) error {
	type plain OpenClawOverride
	var value plain
	unknown, err := decodeConfigFields(data, &value)
	if err != nil {
		return err
	}
	value.unknownFields = unknown
	*cfg = OpenClawOverride(value)
	return nil
}

func (cfg OpenClawOverride) MarshalJSON() ([]byte, error) {
	type plain OpenClawOverride
	return encodeConfigFields(plain(cfg), cfg.unknownFields)
}
