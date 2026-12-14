package mqttsrv

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/hkdf"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"sync"
	"time"
)

const (
	ProtoVersion    byte = 2
	NonceSize            = 16
	MACSize              = 32
	HeaderSize           = 1 + 8 + NonceSize // ver(1) + ts(8) + iv(16) = 25
	MinEnvelopeSize      = HeaderSize + MACSize
	hkdfSalt             = "ec800m-cn-sms-forward/v1/salt"
	infoD2SEnc           = "v1/d2s/enc"
	infoD2SMac           = "v1/d2s/mac"
	infoS2DEnc           = "v1/s2d/enc"
	infoS2DMac           = "v1/s2d/mac"
)

var (
	ErrEmptySecret     = errors.New("mqtt secret must not be empty")
	ErrInvalidEnvelope = errors.New("invalid encrypted envelope")
	ErrInvalidVersion  = errors.New("unsupported protocol version")
	ErrMACMismatch     = errors.New("mac verification failed")
	ErrTimestampSkew   = errors.New("timestamp outside replay window")
	ErrReplayedNonce   = errors.New("replayed nonce")
)

type CryptoBox struct {
	d2sEnc []byte
	d2sMac []byte
	s2dEnc []byte
	s2dMac []byte

	replayWindow time.Duration
	nowFunc      func() time.Time

	mu         sync.Mutex
	seenNonces map[[NonceSize]byte]time.Time
}

func NewCryptoBox(secret string, replayWindow time.Duration) (*CryptoBox, error) {
	if secret == "" {
		return nil, ErrEmptySecret
	}
	if replayWindow <= 0 {
		replayWindow = 120 * time.Second
	}

	secretBytes := []byte(secret)
	saltBytes := []byte(hkdfSalt)

	d2sEnc, err := hkdf.Key(sha256.New, secretBytes, saltBytes, infoD2SEnc, 32)
	if err != nil {
		return nil, fmt.Errorf("derive d2s enc key: %w", err)
	}
	d2sMac, err := hkdf.Key(sha256.New, secretBytes, saltBytes, infoD2SMac, 32)
	if err != nil {
		return nil, fmt.Errorf("derive d2s mac key: %w", err)
	}
	s2dEnc, err := hkdf.Key(sha256.New, secretBytes, saltBytes, infoS2DEnc, 32)
	if err != nil {
		return nil, fmt.Errorf("derive s2d enc key: %w", err)
	}
	s2dMac, err := hkdf.Key(sha256.New, secretBytes, saltBytes, infoS2DMac, 32)
	if err != nil {
		return nil, fmt.Errorf("derive s2d mac key: %w", err)
	}

	return &CryptoBox{
		d2sEnc:       d2sEnc,
		d2sMac:       d2sMac,
		s2dEnc:       s2dEnc,
		s2dMac:       s2dMac,
		replayWindow: replayWindow,
		nowFunc:      time.Now,
		seenNonces:   make(map[[NonceSize]byte]time.Time),
	}, nil
}

func (b *CryptoBox) CleanupExpired() {
	now := b.nowFunc()
	b.mu.Lock()
	defer b.mu.Unlock()
	for nonce, seenAt := range b.seenNonces {
		if now.Sub(seenAt) > b.replayWindow {
			delete(b.seenNonces, nonce)
		}
	}
}

func (b *CryptoBox) checkAndRecordNonce(iv [NonceSize]byte, now time.Time) error {
	b.mu.Lock()
	defer b.mu.Unlock()
	if seenAt, exists := b.seenNonces[iv]; exists {
		if now.Sub(seenAt) <= b.replayWindow {
			return ErrReplayedNonce
		}
	}
	b.seenNonces[iv] = now
	return nil
}

func computeMAC(macKey []byte, topic string, body []byte) []byte {
	h := hmac.New(sha256.New, macKey)
	h.Write([]byte(topic))
	h.Write([]byte{0x00})
	h.Write(body)
	return h.Sum(nil)
}

func aesCTR(key, iv, src []byte) ([]byte, error) {
	if len(src) == 0 {
		return []byte{}, nil
	}
	block, err := aes.NewCipher(key)
	if err != nil {
		return nil, err
	}
	dst := make([]byte, len(src))
	cipher.NewCTR(block, iv).XORKeyStream(dst, src)
	return dst, nil
}

func (b *CryptoBox) encrypt(encKey, macKey []byte, topic string, plaintext []byte, iv []byte) ([]byte, error) {
	if iv == nil {
		iv = make([]byte, NonceSize)
		if _, err := rand.Read(iv); err != nil {
			return nil, fmt.Errorf("generate nonce: %w", err)
		}
	}
	if len(iv) != NonceSize {
		return nil, ErrInvalidEnvelope
	}

	nowSec := b.nowFunc().UTC().Unix()
	ciphertext, err := aesCTR(encKey, iv, plaintext)
	if err != nil {
		return nil, fmt.Errorf("aes-ctr encrypt: %w", err)
	}

	raw := make([]byte, HeaderSize+len(ciphertext)+MACSize)
	raw[0] = ProtoVersion
	binary.BigEndian.PutUint64(raw[1:9], uint64(nowSec))
	copy(raw[9:HeaderSize], iv)
	copy(raw[HeaderSize:HeaderSize+len(ciphertext)], ciphertext)

	body := raw[:HeaderSize+len(ciphertext)]
	mac := computeMAC(macKey, topic, body)
	copy(raw[HeaderSize+len(ciphertext):], mac)

	encoded := make([]byte, base64.StdEncoding.EncodedLen(len(raw)))
	base64.StdEncoding.Encode(encoded, raw)
	return encoded, nil
}

func (b *CryptoBox) decrypt(encKey, macKey []byte, topic string, wire []byte) ([]byte, error) {
	trimmed := bytes.TrimSpace(wire)
	if len(trimmed) == 0 {
		return nil, ErrInvalidEnvelope
	}
	decodedLen := base64.StdEncoding.DecodedLen(len(trimmed))
	buffer := make([]byte, decodedLen)
	n, err := base64.StdEncoding.Decode(buffer, trimmed)
	if err != nil {
		return nil, fmt.Errorf("%w: base64: %v", ErrInvalidEnvelope, err)
	}
	if n < MinEnvelopeSize {
		return nil, ErrInvalidEnvelope
	}
	buffer = buffer[:n]
	if buffer[0] != ProtoVersion {
		return nil, ErrInvalidVersion
	}

	body := buffer[:len(buffer)-MACSize]
	gotMAC := buffer[len(buffer)-MACSize:]
	expectedMAC := computeMAC(macKey, topic, body)
	if !hmac.Equal(gotMAC, expectedMAC) {
		return nil, ErrMACMismatch
	}

	now := b.nowFunc().UTC()
	tsSec := int64(binary.BigEndian.Uint64(buffer[1:9]))
	delta := now.Sub(time.Unix(tsSec, 0).UTC())
	if delta < 0 {
		delta = -delta
	}
	if delta > b.replayWindow {
		return nil, ErrTimestampSkew
	}

	var iv [NonceSize]byte
	copy(iv[:], buffer[9:HeaderSize])
	if err := b.checkAndRecordNonce(iv, now); err != nil {
		return nil, err
	}

	ciphertext := buffer[HeaderSize : len(buffer)-MACSize]
	return aesCTR(encKey, iv[:], ciphertext)
}

// EncryptS2D encrypts a Server -> Device message as Base64 wire bytes.
func (b *CryptoBox) EncryptS2D(topic string, plaintext []byte) ([]byte, error) {
	return b.encrypt(b.s2dEnc, b.s2dMac, topic, plaintext, nil)
}

// DecryptD2S authenticates, replay-checks, and decrypts a Device -> Server Base64 wire message.
func (b *CryptoBox) DecryptD2S(topic string, wire []byte) ([]byte, error) {
	return b.decrypt(b.d2sEnc, b.d2sMac, topic, wire)
}

// EncryptD2S is exposed for testing Device -> Server flows in Go tests.
func (b *CryptoBox) EncryptD2S(topic string, plaintext []byte) ([]byte, error) {
	return b.encrypt(b.d2sEnc, b.d2sMac, topic, plaintext, nil)
}

// DecryptS2D is exposed for testing Server -> Device flows in Go tests.
func (b *CryptoBox) DecryptS2D(topic string, wire []byte) ([]byte, error) {
	return b.decrypt(b.s2dEnc, b.s2dMac, topic, wire)
}
