// Package sdkgateway implements the opt-in Android SDK protocol boundary.
// It does not implement or weaken the game's independently signed wire API.
package sdkgateway

import (
	"crypto/hmac"
	"crypto/sha1"
	"encoding/base64"
	"errors"
	"net/url"
	"sort"
	"strings"
	"unicode/utf8"
)

const maxOAuthHeader = 8192

// percent follows the inspected SDK's BMP UTF-8/unreserved encoding. All
// authentication identifiers are constrained to ASCII by the gateway. Reject
// non-BMP input instead of claiming Java's isolated-surrogate behavior.
func percent(value string) (string, error) {
	if !utf8.ValidString(value) {
		return "", errors.New("invalid UTF-8")
	}
	for _, r := range value {
		if r > 0xffff {
			return "", errors.New("non-BMP input is outside the verified SDK profile")
		}
	}
	const hex = "0123456789ABCDEF"
	var out strings.Builder
	for i := 0; i < len(value); i++ {
		b := value[i]
		if b >= 'A' && b <= 'Z' || b >= 'a' && b <= 'z' || b >= '0' && b <= '9' || strings.ContainsRune("-._~", rune(b)) {
			out.WriteByte(b)
		} else {
			out.WriteByte('%')
			out.WriteByte(hex[b>>4])
			out.WriteByte(hex[b&15])
		}
	}
	return out.String(), nil
}

// baseString intentionally copies raw query fields without URL decoding. Like
// Java String.split("&"), trailing empty fields disappear and the last duplicate
// wins. The HTTP boundary separately forbids OAuth parameters in the query.
func baseString(method, rawURL string, parameters map[string]string) (string, error) {
	u, err := url.Parse(rawURL)
	if err != nil || u.User != nil || u.Fragment != "" || u.Opaque != "" || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" || strings.Contains(u.Host, "%") {
		return "", errors.New("invalid SDK context URL")
	}
	authority := u.Host
	if u.Scheme == "http" && u.Port() == "80" || u.Scheme == "https" && u.Port() == "443" {
		authority = authority[:strings.LastIndex(authority, ":")]
	}
	path := u.EscapedPath()
	if path == "" {
		path = "/"
	}
	values := make(map[string]string, len(parameters))
	for k, v := range parameters {
		values[k] = v
	}
	if u.RawQuery != "" {
		fields := strings.Split(u.RawQuery, "&")
		for len(fields) > 0 && fields[len(fields)-1] == "" {
			fields = fields[:len(fields)-1]
		}
		for _, field := range fields {
			name, value, present := strings.Cut(field, "=")
			if !present {
				value = "null" // StringBuilder.append((String)null).
			}
			values[name] = value
		}
	}
	delete(values, "oauth_signature")
	if len(values) == 0 {
		return "", errors.New("non-signature SDK context parameter required")
	}
	keys := make([]string, 0, len(values))
	for key := range values {
		keys = append(keys, key)
	}
	sort.Strings(keys) // BMP UTF-8 and Java UTF-16 ordering agree in this profile.
	fields := make([]string, 0, len(keys))
	for _, key := range keys {
		name, err := percent(key)
		if err != nil {
			return "", err
		}
		value, err := percent(values[key])
		if err != nil {
			return "", err
		}
		fields = append(fields, name+"="+value)
	}
	parts := []string{method, u.Scheme + "://" + authority + path, strings.Join(fields, "&")}
	for i := range parts {
		parts[i], err = percent(parts[i])
		if err != nil {
			return "", err
		}
	}
	return strings.Join(parts, "&"), nil
}

func hmacSignature(method, rawURL string, parameters map[string]string, secret string) (string, error) {
	context, err := baseString(method, rawURL, parameters)
	if err != nil {
		return "", err
	}
	mac := hmac.New(sha1.New, []byte(secret)) // Direct UTF-8 bytes; no OAuth '&' suffix.
	_, _ = mac.Write([]byte(context))
	return base64.StdEncoding.EncodeToString(mac.Sum(nil)), nil
}

func oauthHeader(parameters map[string]string) (string, error) {
	keys := make([]string, 0, len(parameters))
	for key := range parameters {
		if !oauthName(key) {
			return "", errors.New("invalid OAuth parameter name")
		}
		keys = append(keys, key)
	}
	sort.Strings(keys)
	fields := make([]string, 0, len(keys))
	for _, key := range keys {
		value, err := percent(parameters[key])
		if err != nil {
			return "", err
		}
		fields = append(fields, key+"=\""+value+"\"")
	}
	return "OAuth " + strings.Join(fields, ", "), nil
}

func oauthName(name string) bool {
	if len(name) == 0 || len(name) > 64 {
		return false
	}
	for i, c := range []byte(name) {
		if c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '_' || i > 0 && (c >= '0' && c <= '9' || c == '.' || c == '-') {
			continue
		}
		return false
	}
	return true
}

func parseOAuth(header string) (map[string]string, error) {
	if len(header) > maxOAuthHeader || !strings.HasPrefix(header, "OAuth ") || strings.ContainsAny(header, "\r\n\t") {
		return nil, rejectAuthentication(authOAuthHeaderInvalid, "")
	}
	fields := strings.Split(header[6:], ",")
	if len(fields) == 0 || len(fields) > 12 {
		return nil, rejectAuthentication(authOAuthParameterCountInvalid, "")
	}
	values := make(map[string]string, len(fields))
	for _, field := range fields {
		name, quoted, ok := strings.Cut(strings.TrimSpace(field), "=")
		if !ok || !oauthName(name) || len(quoted) < 2 || quoted[0] != '"' || quoted[len(quoted)-1] != '"' {
			return nil, rejectAuthentication(authOAuthQuotedParameterInvalid, "")
		}
		if _, duplicate := values[name]; duplicate {
			return nil, rejectAuthentication(authOAuthDuplicateParameter, "")
		}
		raw := quoted[1 : len(quoted)-1]
		for i := 0; i < len(raw); i++ {
			if raw[i] < 0x21 || raw[i] > 0x7e || raw[i] == '"' || raw[i] == '\\' {
				return nil, rejectAuthentication(authOAuthEncodingInvalid, "")
			}
		}
		value, err := url.PathUnescape(raw) // A literal '+' is not a form-space.
		if err != nil || !printableASCII(value, 1, 2048) {
			return nil, rejectAuthentication(authOAuthValueInvalid, "")
		}
		values[name] = value
	}
	return values, nil
}

func bodyHash(body []byte) string {
	hash := sha1.Sum(body)
	return base64.StdEncoding.EncodeToString(hash[:])
}

func printableASCII(value string, min, max int) bool {
	if len(value) < min || len(value) > max {
		return false
	}
	for _, c := range []byte(value) {
		if c < 0x21 || c > 0x7e {
			return false
		}
	}
	return true
}
