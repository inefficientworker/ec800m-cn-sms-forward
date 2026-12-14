package datastore

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"fmt"
	"strings"

	"smsback/jsontypes"
)

type Direction bool

const (
	Receive Direction = false
	Send    Direction = true
)

func ParseDirection(value int) Direction {
	if value == 0 {
		return Receive
	}
	return Send
}

func (d Direction) ToInt() int {
	if d == Receive {
		return 0
	}
	return 1
}

func (d Direction) String() string {
	if d == Receive {
		return "receive"
	}
	return "send"
}

func (d Direction) MarshalJSONTo(encoder *jsontext.Encoder) error {
	return json.MarshalEncode(encoder, new(d.ToInt()))
}

func (d *Direction) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	var b int
	if err := json.UnmarshalDecode(decoder, &b); err != nil {
		return err
	}
	*d = ParseDirection(b)
	return nil
}

type SMS struct {
	ID        int                   `json:"id"`
	Direction Direction             `json:"direction"`
	Time      jsontypes.Time        `json:"time"`
	Peer      jsontypes.PhoneNumber `json:"peer"`
	Content   string                `json:"content"`
}

func (s *SMS) Validate() error {
	normalized, err := jsontypes.NormalizePeer(string(s.Peer))
	if err != nil {
		return fmt.Errorf("peer: %w", err)
	}
	s.Peer = jsontypes.PhoneNumber(normalized)
	s.Content = strings.ToValidUTF8(s.Content, "\uFFFD")
	return nil
}

type ConversationSummary struct {
	Peer          jsontypes.PhoneNumber `json:"peer"`
	LastID        int                   `json:"last_id"`
	LastDirection Direction             `json:"last_direction"`
	LastTime      jsontypes.Time        `json:"last_time"`
	LastContent   string                `json:"last_content"`
	TotalCount    int64                 `json:"total_count"`
	ReceiveCount  int64                 `json:"receive_count"`
	SendCount     int64                 `json:"send_count"`
}

type Stats struct {
	Total    int64 `json:"total"`
	Received int64 `json:"received"`
	Sent     int64 `json:"sent"`
	Peers    int64 `json:"peers"`
}
