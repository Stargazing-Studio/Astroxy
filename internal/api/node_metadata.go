package api

import (
	"encoding/json"
	"fmt"
	"github.com/Stargazing-Studio/Astroxy/internal/model"
)

func patchAsset(value any) (model.AssetMetadata, error) {
	var asset model.AssetMetadata
	if value == nil {
		return asset, nil
	}
	raw, err := json.Marshal(value)
	if err != nil {
		return asset, err
	}
	if err = json.Unmarshal(raw, &asset); err != nil {
		return asset, fmt.Errorf("invalid asset metadata: %w", err)
	}
	return asset, asset.Validate()
}

func patchNodeMetadata(p *model.Proxy, body map[string]any) error {
	if value, ok := body["allowedClientIds"]; ok {
		raw, err := json.Marshal(value)
		if err != nil {
			return err
		}
		var ids []string
		if json.Unmarshal(raw, &ids) != nil || len(ids) > 64 {
			return fmt.Errorf("allowedClientIds must contain at most 64 IDs")
		}
		for _, id := range ids {
			if id == "" || len(id) > 80 {
				return fmt.Errorf("invalid client ID")
			}
		}
		p.AllowedClientIDs = ids
	}

	for _, key := range []string{"pinned", "retained"} {
		if value, ok := body[key]; ok {
			flag, valid := value.(bool)
			if !valid {
				return fmt.Errorf("%s must be a boolean", key)
			}
			if key == "pinned" {
				p.Pinned = flag
			} else {
				p.Retained = flag
			}
		}
	}
	if value, ok := body["asset"]; ok {
		asset, err := patchAsset(value)
		if err != nil {
			return err
		}
		p.Asset = asset
	}
	return nil
}
