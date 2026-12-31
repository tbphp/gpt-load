package dialect

import (
	"bytes"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
)

const maxJSONNestingDepth = 10000

var (
	errInvalidJSONSyntax = errors.New("invalid JSON")
	errExceedsMaxDepth   = errors.New("exceeded max depth")
)

// ExtractTopLevelJSONString validates that body is a single JSON object and
// returns the string value of a top-level field without allocating memory for
// unrelated fields (such as large base64 payloads). If the field is absent or
// null, present is false and err is nil. If the field is present with a
// non-string, non-null value, err is non-nil.
func ExtractTopLevelJSONString(body []byte, field string) (value string, present bool, err error) {
	var rawVal []byte
	var found bool
	var dupCount int

	err = scanTopLevelJSONObject(body, func(keyRaw []byte, keyHasEscape bool, valStart, valEnd int) error {
		if !jsonKeyMatches(keyRaw, keyHasEscape, field) {
			return nil
		}
		dupCount++
		rawVal = body[valStart:valEnd]
		found = true
		return nil
	})
	if err != nil {
		return "", false, err
	}
	if !found {
		return "", false, nil
	}
	if dupCount > 1 {
		// Mirror encoding/json object decoding if duplicate keys ever appear.
		var decoded map[string]json.RawMessage
		if err := json.Unmarshal(body, &decoded); err != nil {
			return "", false, err
		}
		rawVal = bytes.TrimSpace(decoded[field])
	}
	if bytes.Equal(rawVal, []byte("null")) {
		return "", false, nil
	}
	if len(rawVal) < 2 || rawVal[0] != '"' {
		return "", false, fmt.Errorf("JSON field %q is not a string", field)
	}
	var out string
	if err := json.Unmarshal(rawVal, &out); err != nil {
		return "", false, err
	}
	return out, true, nil
}

// scanTopLevelJSONObject validates that body is a single JSON object with no
// trailing tokens and invokes onField for each top-level key/value pair.
// keyRaw holds the unquoted content of the key literal (between quotes).
// valStart and valEnd mark the exact byte range of the value token in body.
func scanTopLevelJSONObject(
	body []byte,
	onField func(keyRaw []byte, keyHasEscape bool, valStart, valEnd int) error,
) error {
	s := jsonScanner{src: body, depth: 1}
	s.skipWS()
	if s.pos >= len(s.src) || s.src[s.pos] != '{' {
		return fmt.Errorf("decode JSON object")
	}
	s.pos++
	s.skipWS()
	if s.pos < len(s.src) && s.src[s.pos] == '}' {
		s.pos++
		s.skipWS()
		if s.pos != len(s.src) {
			return fmt.Errorf("decode JSON object: trailing content")
		}
		return nil
	}

	for {
		if s.pos >= len(s.src) || s.src[s.pos] != '"' {
			return fmt.Errorf("decode JSON object")
		}
		kStart, kEnd, hasEscape, err := s.scanString()
		if err != nil {
			return fmt.Errorf("decode JSON object")
		}
		s.skipWS()
		if s.pos >= len(s.src) || s.src[s.pos] != ':' {
			return fmt.Errorf("decode JSON object")
		}
		s.pos++
		s.skipWS()

		vStart := s.pos
		if err := s.scanValue(); err != nil {
			return fmt.Errorf("decode JSON object")
		}
		vEnd := s.pos

		if onField != nil {
			if err := onField(s.src[kStart+1:kEnd-1], hasEscape, vStart, vEnd); err != nil {
				return err
			}
		}

		s.skipWS()
		if s.pos >= len(s.src) {
			return fmt.Errorf("decode JSON object")
		}
		switch s.src[s.pos] {
		case ',':
			s.pos++
			s.skipWS()
		case '}':
			s.pos++
			s.skipWS()
			if s.pos != len(s.src) {
				return fmt.Errorf("decode JSON object: trailing content")
			}
			return nil
		default:
			return fmt.Errorf("decode JSON object")
		}
	}
}

func jsonKeyMatches(keyRaw []byte, hasEscape bool, target string) bool {
	if !hasEscape {
		return len(keyRaw) == len(target) && string(keyRaw) == target
	}
	var decoded string
	// Reconstruct quoted literal from body without allocating unless escaped.
	quoted := make([]byte, 0, len(keyRaw)+2)
	quoted = append(quoted, '"')
	quoted = append(quoted, keyRaw...)
	quoted = append(quoted, '"')
	if err := json.Unmarshal(quoted, &decoded); err != nil {
		return false
	}
	return decoded == target
}

type jsonScanner struct {
	src   []byte
	pos   int
	depth int
}

func (s *jsonScanner) enterContainer() error {
	s.depth++
	if s.depth > maxJSONNestingDepth {
		return errExceedsMaxDepth
	}
	return nil
}

func (s *jsonScanner) leaveContainer() {
	s.depth--
}

func (s *jsonScanner) skipWS() {
	for s.pos < len(s.src) {
		switch s.src[s.pos] {
		case ' ', '\t', '\n', '\r':
			s.pos++
		default:
			return
		}
	}
}

func (s *jsonScanner) scanValue() error {
	if s.pos >= len(s.src) {
		return errInvalidJSONSyntax
	}
	switch s.src[s.pos] {
	case '"':
		_, _, _, err := s.scanString()
		return err
	case '{':
		return s.scanObject()
	case '[':
		return s.scanArray()
	case 't':
		if s.pos+4 <= len(s.src) && string(s.src[s.pos:s.pos+4]) == "true" {
			s.pos += 4
			return nil
		}
		return errInvalidJSONSyntax
	case 'f':
		if s.pos+5 <= len(s.src) && string(s.src[s.pos:s.pos+5]) == "false" {
			s.pos += 5
			return nil
		}
		return errInvalidJSONSyntax
	case 'n':
		if s.pos+4 <= len(s.src) && string(s.src[s.pos:s.pos+4]) == "null" {
			s.pos += 4
			return nil
		}
		return errInvalidJSONSyntax
	default:
		return s.scanNumber()
	}
}

func (s *jsonScanner) scanString() (start int, end int, hasEscape bool, err error) {
	if s.pos >= len(s.src) || s.src[s.pos] != '"' {
		return 0, 0, false, errInvalidJSONSyntax
	}
	start = s.pos
	p := s.pos + 1
	src := s.src
	n := len(src)

	const (
		lo01 = uint64(0x0101010101010101)
		hi80 = uint64(0x8080808080808080)
	)
	for p < n {
		for p+8 <= n {
			w := binary.LittleEndian.Uint64(src[p:])
			hasCtrl := (w - 0x20*lo01) &^ w & hi80
			xQuote := w ^ (0x22 * lo01)
			hasQuote := (xQuote - lo01) &^ xQuote & hi80
			xSlash := w ^ (0x5c * lo01)
			hasSlash := (xSlash - lo01) &^ xSlash & hi80
			if (hasCtrl | hasQuote | hasSlash) != 0 {
				break
			}
			p += 8
		}
		if p >= n {
			break
		}
		b := src[p]
		if b >= 0x20 && b != '"' && b != '\\' {
			p++
			continue
		}
		if b == '"' {
			s.pos = p + 1
			return start, s.pos, hasEscape, nil
		}
		if b == '\\' {
			hasEscape = true
			p++
			if p >= n {
				return 0, 0, false, errInvalidJSONSyntax
			}
			esc := src[p]
			switch esc {
			case '"', '\\', '/', 'b', 'f', 'n', 'r', 't':
				p++
			case 'u':
				p++
				if p+4 > n {
					return 0, 0, false, errInvalidJSONSyntax
				}
				for i := 0; i < 4; i++ {
					if !isHexDigit(src[p+i]) {
						return 0, 0, false, errInvalidJSONSyntax
					}
				}
				p += 4
			default:
				return 0, 0, false, errInvalidJSONSyntax
			}
			continue
		}
		// Unescaped control character (< 0x20).
		return 0, 0, false, errInvalidJSONSyntax
	}
	return 0, 0, false, errInvalidJSONSyntax
}

func (s *jsonScanner) scanObject() error {
	if err := s.enterContainer(); err != nil {
		return err
	}
	defer s.leaveContainer()

	s.pos++ // '{'
	s.skipWS()
	if s.pos < len(s.src) && s.src[s.pos] == '}' {
		s.pos++
		return nil
	}
	for {
		if _, _, _, err := s.scanString(); err != nil {
			return err
		}
		s.skipWS()
		if s.pos >= len(s.src) || s.src[s.pos] != ':' {
			return errInvalidJSONSyntax
		}
		s.pos++
		s.skipWS()
		if err := s.scanValue(); err != nil {
			return err
		}
		s.skipWS()
		if s.pos >= len(s.src) {
			return errInvalidJSONSyntax
		}
		switch s.src[s.pos] {
		case ',':
			s.pos++
			s.skipWS()
		case '}':
			s.pos++
			return nil
		default:
			return errInvalidJSONSyntax
		}
	}
}

func (s *jsonScanner) scanArray() error {
	if err := s.enterContainer(); err != nil {
		return err
	}
	defer s.leaveContainer()

	s.pos++ // '['
	s.skipWS()
	if s.pos < len(s.src) && s.src[s.pos] == ']' {
		s.pos++
		return nil
	}
	for {
		if err := s.scanValue(); err != nil {
			return err
		}
		s.skipWS()
		if s.pos >= len(s.src) {
			return errInvalidJSONSyntax
		}
		switch s.src[s.pos] {
		case ',':
			s.pos++
			s.skipWS()
		case ']':
			s.pos++
			return nil
		default:
			return errInvalidJSONSyntax
		}
	}
}

func (s *jsonScanner) scanNumber() error {
	src := s.src
	p := s.pos
	n := len(src)
	if p < n && src[p] == '-' {
		p++
	}
	if p >= n {
		return errInvalidJSONSyntax
	}
	if src[p] == '0' {
		p++
	} else if src[p] >= '1' && src[p] <= '9' {
		p++
		for p < n && src[p] >= '0' && src[p] <= '9' {
			p++
		}
	} else {
		return errInvalidJSONSyntax
	}
	if p < n && src[p] == '.' {
		p++
		if p >= n || src[p] < '0' || src[p] > '9' {
			return errInvalidJSONSyntax
		}
		for p < n && src[p] >= '0' && src[p] <= '9' {
			p++
		}
	}
	if p < n && (src[p] == 'e' || src[p] == 'E') {
		p++
		if p < n && (src[p] == '+' || src[p] == '-') {
			p++
		}
		if p >= n || src[p] < '0' || src[p] > '9' {
			return errInvalidJSONSyntax
		}
		for p < n && src[p] >= '0' && src[p] <= '9' {
			p++
		}
	}
	s.pos = p
	return nil
}

func isHexDigit(b byte) bool {
	return (b >= '0' && b <= '9') || (b >= 'a' && b <= 'f') || (b >= 'A' && b <= 'F')
}

// ScanImagesJSONStrings validates that body is a single JSON value with no
// trailing tokens and invokes match on string values other than direct
// object-property string values keyed by "b64_json". If body is not valid JSON,
// valid is false and matched is false.
func ScanImagesJSONStrings(body []byte, match func(string) bool) (matched bool, valid bool) {
	s := jsonScanner{src: body}
	s.skipWS()
	matched, err := s.scanImagesValue(false, match)
	if err != nil {
		return false, false
	}
	if matched {
		return true, true
	}
	s.skipWS()
	if s.pos != len(s.src) {
		return false, false
	}
	return false, true
}

func (s *jsonScanner) scanImagesValue(skipString bool, match func(string) bool) (bool, error) {
	if s.pos >= len(s.src) {
		return false, errInvalidJSONSyntax
	}
	switch s.src[s.pos] {
	case '"':
		start, end, hasEscape, err := s.scanString()
		if err != nil {
			return false, err
		}
		if skipString || match == nil {
			return false, nil
		}
		var str string
		if !hasEscape {
			str = string(s.src[start+1 : end-1])
		} else if err := json.Unmarshal(s.src[start:end], &str); err != nil {
			return false, err
		}
		return match(str), nil
	case '{':
		if err := s.enterContainer(); err != nil {
			return false, err
		}
		defer s.leaveContainer()

		s.pos++
		s.skipWS()
		if s.pos < len(s.src) && s.src[s.pos] == '}' {
			s.pos++
			return false, nil
		}
		for {
			kStart, kEnd, kHasEscape, err := s.scanString()
			if err != nil {
				return false, err
			}
			isB64 := jsonKeyMatches(s.src[kStart+1:kEnd-1], kHasEscape, "b64_json")
			s.skipWS()
			if s.pos >= len(s.src) || s.src[s.pos] != ':' {
				return false, errInvalidJSONSyntax
			}
			s.pos++
			s.skipWS()
			matched, err := s.scanImagesValue(isB64, match)
			if err != nil || matched {
				return matched, err
			}
			s.skipWS()
			if s.pos >= len(s.src) {
				return false, errInvalidJSONSyntax
			}
			switch s.src[s.pos] {
			case ',':
				s.pos++
				s.skipWS()
			case '}':
				s.pos++
				return false, nil
			default:
				return false, errInvalidJSONSyntax
			}
		}
	case '[':
		if err := s.enterContainer(); err != nil {
			return false, err
		}
		defer s.leaveContainer()

		s.pos++
		s.skipWS()
		if s.pos < len(s.src) && s.src[s.pos] == ']' {
			s.pos++
			return false, nil
		}
		for {
			matched, err := s.scanImagesValue(false, match)
			if err != nil || matched {
				return matched, err
			}
			s.skipWS()
			if s.pos >= len(s.src) {
				return false, errInvalidJSONSyntax
			}
			switch s.src[s.pos] {
			case ',':
				s.pos++
				s.skipWS()
			case ']':
				s.pos++
				return false, nil
			default:
				return false, errInvalidJSONSyntax
			}
		}
	case 't':
		if s.pos+4 <= len(s.src) && string(s.src[s.pos:s.pos+4]) == "true" {
			s.pos += 4
			return false, nil
		}
		return false, errInvalidJSONSyntax
	case 'f':
		if s.pos+5 <= len(s.src) && string(s.src[s.pos:s.pos+5]) == "false" {
			s.pos += 5
			return false, nil
		}
		return false, errInvalidJSONSyntax
	case 'n':
		if s.pos+4 <= len(s.src) && string(s.src[s.pos:s.pos+4]) == "null" {
			s.pos += 4
			return false, nil
		}
		return false, errInvalidJSONSyntax
	default:
		return false, s.scanNumber()
	}
}
