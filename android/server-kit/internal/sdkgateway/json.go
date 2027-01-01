package sdkgateway

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"unicode/utf8"
)

// Go's ordinary JSON decoder accepts duplicate keys. Reject them before typed
// parsing, including nested objects, so signed requests have one interpretation.
func strictJSON(body []byte, target any, unknownFields bool) error {
	if !utf8.Valid(body) {
		return errors.New("invalid JSON UTF-8")
	}
	d := json.NewDecoder(bytes.NewReader(body))
	d.UseNumber()
	count := 0
	if err := walkJSON(d, 0, &count); err != nil {
		return err
	}
	if _, err := d.Token(); err != io.EOF {
		return errors.New("expected one JSON document")
	}
	d = json.NewDecoder(bytes.NewReader(body))
	if unknownFields {
		d.DisallowUnknownFields()
	}
	if err := d.Decode(target); err != nil {
		return errors.New("invalid JSON fields")
	}
	return nil
}

func walkJSON(d *json.Decoder, depth int, count *int) error {
	*count++
	if depth > 16 || *count > 65536 {
		return errors.New("JSON structure too large")
	}
	token, err := d.Token()
	if err != nil {
		return errors.New("invalid JSON structure")
	}
	delimiter, container := token.(json.Delim)
	if !container {
		return nil
	}
	switch delimiter {
	case '{':
		keys := map[string]bool{}
		for d.More() {
			key, err := d.Token()
			name, ok := key.(string)
			if err != nil || !ok || keys[name] {
				return errors.New("invalid or duplicate JSON object key")
			}
			keys[name] = true
			if err := walkJSON(d, depth+1, count); err != nil {
				return err
			}
		}
	case '[':
		for d.More() {
			if err := walkJSON(d, depth+1, count); err != nil {
				return err
			}
		}
	default:
		return errors.New("invalid JSON container")
	}
	end, err := d.Token()
	if err != nil || delimiter == '{' && end != json.Delim('}') || delimiter == '[' && end != json.Delim(']') {
		return errors.New("invalid JSON terminator")
	}
	return nil
}
