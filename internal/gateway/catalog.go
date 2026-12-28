package gateway

import (
	"encoding/json"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
)

// The manifest is filtered by the requested client protocol version. Keep a
// known compatible baseline even when an older CLI last wrote the shared cache.
const catalogFloor = "0.180.0"

// catalogVersion reads only the version hint, never cached model names, user
// configuration or auth.json. The active OAuth account supplies the catalogue.
func catalogVersion() string {
	dir := os.Getenv("CODEX_HOME")
	if dir == "" {
		home, err := os.UserHomeDir()
		if err != nil {
			return catalogFloor
		}
		dir = filepath.Join(home, ".codex")
	}
	if !filepath.IsAbs(dir) || strings.HasPrefix(filepath.Clean(dir), `\\`) {
		return catalogFloor
	}
	f, err := os.Open(filepath.Join(dir, "models_cache.json"))
	if err != nil {
		return catalogFloor
	}
	defer f.Close()
	const limit = 8 << 20
	data, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil || len(data) > limit {
		return catalogFloor
	}
	var cache struct {
		Version string `json:"client_version"`
	}
	if json.Unmarshal(data, &cache) != nil {
		return catalogFloor
	}
	version := strings.TrimSpace(cache.Version)
	if slices.Compare(versionParts(version), versionParts(catalogFloor)) <= 0 {
		return catalogFloor
	}
	return version
}

// Only a bounded stable x.y.z is allowed to reach the query and Version header.
func versionParts(version string) []uint32 {
	if len(version) > 32 {
		return nil
	}
	parts := strings.Split(version, ".")
	if len(parts) != 3 {
		return nil
	}
	out := make([]uint32, 3)
	for i, part := range parts {
		n, err := strconv.ParseUint(part, 10, 32)
		if err != nil || strconv.FormatUint(n, 10) != part {
			return nil
		}
		out[i] = uint32(n)
	}
	return out
}
