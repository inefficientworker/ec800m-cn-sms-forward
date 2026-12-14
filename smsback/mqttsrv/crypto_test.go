package mqttsrv

import (
	"bytes"
	"encoding/binary"
	"errors"
	"testing"
	"time"

	"smsback/datastore"
)

func TestCryptoBoxRoundTripAndSecurity(t *testing.T) {
	fixedNow := time.Date(2026, 12, 13, 13, 0, 0, 0, time.UTC)

	box, err := NewCryptoBox("super-secret-key-at-least-32-chars!!", 120*time.Second)
	if err != nil {
		t.Fatalf("NewCryptoBox: %v", err)
	}
	box.nowFunc = func() time.Time { return fixedNow }

	// 1. Device -> Server roundtrip
	pt := []byte("hello sms 验证码 123456")
	wire, err := box.EncryptD2S(TopicOnReceive, pt)
	if err != nil {
		t.Fatalf("EncryptD2S: %v", err)
	}
	// Verify wire has no commas, CR, LF, or NUL (BW16 AT safe)
	if bytes.ContainsAny(wire, ",\r\n\x00") {
		t.Fatalf("wire payload contains AT-unsafe chars: %q", wire)
	}

	got, err := box.DecryptD2S(TopicOnReceive, wire)
	if err != nil {
		t.Fatalf("DecryptD2S: %v", err)
	}
	if !bytes.Equal(got, pt) {
		t.Fatalf("decrypted mismatch: got %q want %q", got, pt)
	}

	// 2. Replay of exact same packet must be rejected
	if _, err := box.DecryptD2S(TopicOnReceive, wire); !errors.Is(err, ErrReplayedNonce) {
		t.Fatalf("expected ErrReplayedNonce, got %v", err)
	}

	// 3. Wrong topic (cross-topic replay) must fail MAC
	wire2, _ := box.EncryptD2S(TopicOnReceive, pt)
	if _, err := box.DecryptD2S(TopicSendResult, wire2); !errors.Is(err, ErrMACMismatch) {
		t.Fatalf("expected ErrMACMismatch for wrong topic, got %v", err)
	}

	// 4. Direction isolation: D2S packet cannot decrypt as S2D
	if _, err := box.DecryptS2D(TopicOnReceive, wire2); !errors.Is(err, ErrMACMismatch) {
		t.Fatalf("expected ErrMACMismatch across directions, got %v", err)
	}

	// 5. Expired timestamp must fail
	box.nowFunc = func() time.Time { return fixedNow.Add(5 * time.Minute) }
	if _, err := box.DecryptD2S(TopicOnReceive, wire2); !errors.Is(err, ErrTimestampSkew) {
		t.Fatalf("expected ErrTimestampSkew, got %v", err)
	}

	// 6. Malformed/short packets must not panic
	for _, bad := range [][]byte{nil, {}, []byte("not-base64!!!"), []byte("AAAA")} {
		if _, err := box.DecryptD2S(TopicOnReceive, bad); err == nil {
			t.Fatalf("expected error for malformed input %q", bad)
		}
	}
}

func TestBinaryFrameCodecs(t *testing.T) {
	// Build a v1/sms/on_receive frame matching crypto_proto.py encode_sms_record
	peer := "10086"
	content := "您的验证码是 654321"
	buf := new(bytes.Buffer)
	buf.WriteByte(0) // Receive
	_ = binary.Write(buf, binary.BigEndian, uint64(0))
	_ = binary.Write(buf, binary.BigEndian, int64(1797167327))
	buf.WriteByte(byte(len(peer)))
	buf.WriteString(peer)
	_ = binary.Write(buf, binary.BigEndian, uint32(len(content)))
	buf.WriteString(content)

	sms, reqID, err := DecodeSMSRecord(buf.Bytes())
	if err != nil {
		t.Fatalf("DecodeSMSRecord: %v", err)
	}
	if sms.Direction != datastore.Receive || reqID != 0 || sms.Peer != "10086" || sms.Content != content {
		t.Fatalf("unexpected decoded SMS: %+v reqID=%d", sms, reqID)
	}

	// Send request encoding
	reqBytes, err := EncodeSendRequest(42, "+8613800138000", "Hello 世界")
	if err != nil {
		t.Fatalf("EncodeSendRequest: %v", err)
	}
	if len(reqBytes) == 0 {
		t.Fatal("empty send request")
	}

	// Send result decoding
	resBuf := new(bytes.Buffer)
	_ = binary.Write(resBuf, binary.BigEndian, uint64(42))
	resBuf.WriteByte(0)
	errMsg := "sendPduMsg returned -1"
	_ = binary.Write(resBuf, binary.BigEndian, uint16(len(errMsg)))
	resBuf.WriteString(errMsg)

	res, err := DecodeSendResult(resBuf.Bytes())
	if err != nil {
		t.Fatalf("DecodeSendResult: %v", err)
	}
	if res.ReqID != 42 || res.OK || res.Error != errMsg {
		t.Fatalf("unexpected SendResult: %+v", res)
	}
}
