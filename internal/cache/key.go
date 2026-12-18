package cache

import "regexp"

// unsafeCacheKeyChars matches anything that is not a single safe file-name
// character. Service names come from YAML and input files, so a name like
// "../x" or "services/api" must never create a directory or escape cacheDir.
var unsafeCacheKeyChars = regexp.MustCompile(`[^A-Za-z0-9_.-]`)

// cacheKey converts a service name into one safe path element. The ".json"
// suffix added by callers makes "." and ".." harmless as well.
func cacheKey(serviceName string) string {
	key := unsafeCacheKeyChars.ReplaceAllString(serviceName, "_")
	if key == "" {
		key = "_"
	}
	return key
}
