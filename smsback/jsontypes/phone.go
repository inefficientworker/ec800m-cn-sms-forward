package jsontypes

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"strings"

	"github.com/nyaruka/phonenumbers/v2"
)

const defaultRegion = "CN"

var (
	ErrEmptyPeer   = errors.New("empty phone number")
	ErrInvalidPeer = errors.New("invalid phone number")
)

// NormalizePeer normalizes standard phone numbers to E.164 (default region CN)
// while preserving valid shortcodes, service numbers (e.g. 10086, 1069xxxx, 95588),
// and alphanumeric sender IDs.
func NormalizePeer(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ErrEmptyPeer
	}
	if len(trimmed) > 64 {
		return "", ErrInvalidPeer
	}
	for _, r := range trimmed {
		if r < 0x20 || r == 0x7f {
			return "", ErrInvalidPeer
		}
	}

	if pn, err := phonenumbers.Parse(trimmed, defaultRegion); err == nil && phonenumbers.IsValidNumber(pn) {
		return phonenumbers.Format(pn, phonenumbers.E164), nil
	}

	return trimmed, nil
}

// ValidateDialPeer validates an outgoing SMS recipient. It allows standard phone
// numbers (normalized to E.164) as well as dialable shortcodes/service numbers.
func ValidateDialPeer(raw string) (string, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return "", ErrEmptyPeer
	}

	var b strings.Builder
	b.Grow(len(trimmed))
	hasDigit := false
	for i, r := range trimmed {
		switch {
		case r >= '0' && r <= '9':
			hasDigit = true
			b.WriteRune(r)
		case r == '+' && i == 0:
			b.WriteRune(r)
		case r == '*' || r == '#':
			b.WriteRune(r)
		case r == ' ' || r == '-':
			// Ignore common visual separators
		default:
			return "", ErrInvalidPeer
		}
	}

	cleaned := b.String()
	if !hasDigit || len(cleaned) == 0 || len(cleaned) > 32 {
		return "", ErrInvalidPeer
	}

	if pn, err := phonenumbers.Parse(cleaned, defaultRegion); err == nil && phonenumbers.IsValidNumber(pn) {
		return phonenumbers.Format(pn, phonenumbers.E164), nil
	}

	return cleaned, nil
}

// FormatPhoneNumber formats a parsed phone number in E.164 format.
func FormatPhoneNumber(phoneNumber *phonenumbers.PhoneNumber) string {
	return phonenumbers.Format(phoneNumber, phonenumbers.E164)
}

// ParsePhoneNumber parses a phone number with default region CN.
func ParsePhoneNumber(phoneNumber string) (*phonenumbers.PhoneNumber, error) {
	return phonenumbers.Parse(phoneNumber, defaultRegion)
}

// PhoneNumber represents a normalized SMS peer (E.164 number, shortcode, or sender ID).
type PhoneNumber string

func (p PhoneNumber) String() string {
	return string(p)
}

func (p PhoneNumber) MarshalJSONTo(encoder *jsontext.Encoder) error {
	return json.MarshalEncode(encoder, new(string(p)))
}

func (p *PhoneNumber) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	var raw string
	if err := json.UnmarshalDecode(decoder, &raw); err != nil {
		return err
	}
	normalized, err := NormalizePeer(raw)
	if err != nil {
		return err
	}
	*p = PhoneNumber(normalized)
	return nil
}
