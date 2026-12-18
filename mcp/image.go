package mcp

import (
	"encoding/base64"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
)

const imageLimit = 8 << 20

const imageCount = 20

var imageTypes = map[string]string{".png": "image/png", ".jpg": "image/jpeg", ".jpeg": "image/jpeg", ".gif": "image/gif", ".webp": "image/webp"}

func shown(result string, key string) []content {
	out := []content{{Type: "text", Text: result}}
	if key == "" {
		return out
	}
	var size int64
	for _, path := range imagePaths(strings.TrimSpace(result), strings.Split(key, ".")) {
		if len(out) > imageCount {
			break
		}
		kind, known := imageTypes[strings.ToLower(filepath.Ext(path))]
		if !known {
			continue
		}
		info, err := os.Stat(path)
		if err != nil || info.IsDir() || size+info.Size() > imageLimit {
			continue
		}
		raw, err := os.ReadFile(path)
		if err != nil {
			continue
		}
		size += info.Size()
		out = append(out, content{Type: "image", Data: base64.StdEncoding.EncodeToString(raw), MimeType: kind})
	}
	return out
}

func imagePaths(value any, keys []string) []string {
	switch held := value.(type) {
	case string:
		var decoded any
		if json.NewDecoder(strings.NewReader(held)).Decode(&decoded) == nil {
			switch decoded.(type) {
			case map[string]any, []any:
				return imagePaths(decoded, keys)
			}
		}
		return []string{held}
	case []any:
		var paths []string
		for _, entry := range held {
			paths = append(paths, imagePaths(entry, keys)...)
		}
		return paths
	case map[string]any:
		if len(keys) == 0 {
			return nil
		}
		return imagePaths(held[keys[0]], keys[1:])
	}
	return nil
}
