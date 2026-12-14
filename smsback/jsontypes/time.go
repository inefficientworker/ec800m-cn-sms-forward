package jsontypes

import (
	"encoding/json/jsontext"
	"encoding/json/v2"
	"time"
)

type Time time.Time

func (t *Time) MarshalJSONTo(encoder *jsontext.Encoder) error {
	return json.MarshalEncode(encoder, new((*time.Time)(t).UTC().Unix()))
}

func (t *Time) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	var timestamp int64
	err := json.UnmarshalDecode(decoder, &timestamp)
	if err != nil {
		return err
	}
	*t = (Time)(time.Unix(timestamp, 0))
	return nil
}
