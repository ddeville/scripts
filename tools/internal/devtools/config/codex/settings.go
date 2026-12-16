// Package codex applies the desktop's shared settings to a devbox's Codex config.
package codex

import (
	"errors"
	"fmt"
	"reflect"

	"github.com/pelletier/go-toml/v2"
)

var errLocalTOML = errors.New("invalid local TOML")

// Merge overrides shared keys, preserving machine-specific values in each table.
func Merge(local, shared []byte) ([]byte, error) {
	var settings map[string]any
	if err := toml.Unmarshal(shared, &settings); err != nil {
		return nil, fmt.Errorf("parse shared settings: %w", err)
	}

	if len(local) == 0 {
		return shared, nil
	}

	config := make(map[string]any)
	if err := toml.Unmarshal(local, &config); err != nil {
		// The remote helper returns errors over SSH. Keep local file contents private.
		if parse, ok := errors.AsType[*toml.DecodeError](err); ok {
			line, column := parse.Position()
			return nil, fmt.Errorf("%w at line %d, column %d", errLocalTOML, line, column)
		}

		return nil, errLocalTOML
	}

	if !merge(config, settings) {
		return local, nil
	}

	data, err := toml.Marshal(config)
	if err != nil {
		return nil, fmt.Errorf("encode Codex settings: %w", err)
	}

	return data, nil
}

func merge(config, shared map[string]any) bool {
	changed := false

	for key, value := range shared {
		dst, dstTable := config[key].(map[string]any)
		src, srcTable := value.(map[string]any)

		if dstTable && srcTable {
			changed = merge(dst, src) || changed
		} else if !reflect.DeepEqual(config[key], value) {
			config[key] = value
			changed = true
		}
	}

	return changed
}
