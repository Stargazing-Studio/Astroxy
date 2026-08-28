package source

import (
	"encoding/base64"
	"encoding/json"
	"strconv"
)

// base64StdEncode returns the standard base64 encoding of b. Kept as a helper
// so the test file doesn't need to import encoding/base64 directly.
func base64StdEncode(b []byte) string {
	return base64.StdEncoding.EncodeToString(b)
}

// jsonUnmarshal is a tiny wrapper kept in a helper file so the v2base64 parser
// doesn't pull a direct json import in its main file. It exists purely for
// readability of the parser logic.
func jsonUnmarshal(b []byte, v any) error {
	return json.Unmarshal(b, v)
}

// asString coerces an any to a string, useful for JSON values that may decode
// as either string or number.
func asString(v any) string {
	switch s := v.(type) {
	case string:
		return s
	case float64:
		return strconv.FormatInt(int64(s), 10)
	default:
		return ""
	}
}
