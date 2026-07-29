package source

import (
	"encoding/base64"
	"encoding/json"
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
		return strconvFormatInt(int64(s))
	default:
		return ""
	}
}

// strconvFormatInt is split out so we avoid importing strconv in this helper
// file's docstring; it simply formats an int64.
func strconvFormatInt(n int64) string {
	return jsonInt(n)
}

// jsonInt formats n as a decimal string.
func jsonInt(n int64) string {
	if n == 0 {
		return "0"
	}
	negative := false
	if n < 0 {
		negative = true
		n = -n
	}
	var buf [20]byte
	i := len(buf)
	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}
	if negative {
		i--
		buf[i] = '-'
	}
	return string(buf[i:])
}
