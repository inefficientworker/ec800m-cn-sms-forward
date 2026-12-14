# Bidirectional AES-256-CTR + HMAC-SHA256 (Encrypt-then-MAC) + HKDF-SHA256
# Compatible with QuecPython (MicroPython 1.12/1.13) and CPython 3 for testing.

try:
    import uhashlib as _hashlib
except ImportError:
    import hashlib as _hashlib

try:
    import ubinascii as _binascii
except ImportError:
    import binascii as _binascii

try:
    import ustruct as _struct
except ImportError:
    import struct as _struct

try:
    import urandom as _random
except ImportError:
    import random as _random

try:
    import utime as _time
except ImportError:
    import time as _time

try:
    import ucryptolib as _cryptolib
except ImportError:
    _cryptolib = None


PROTO_VERSION = 2
NONCE_SIZE = 16
MAC_SIZE = 32
HEADER_SIZE = 1 + 8 + NONCE_SIZE  # ver(1) + ts(8) + iv(16) = 25
MIN_ENVELOPE_SIZE = HEADER_SIZE + MAC_SIZE  # 57 bytes

HKDF_SALT = b"ec800m-cn-sms-forward/v1/salt"
INFO_D2S_ENC = b"v1/d2s/enc"
INFO_D2S_MAC = b"v1/d2s/mac"
INFO_S2D_ENC = b"v1/s2d/enc"
INFO_S2D_MAC = b"v1/s2d/mac"

TOPIC_SMS_SEND = "v1/sms/send"
TOPIC_ON_RECEIVE = "v1/sms/on_receive"
TOPIC_SEND_RESULT = "v1/sms/send_result"

DIR_RECEIVE = 0
DIR_SEND = 1

MAX_CONTENT_LEN = 65535
MAX_SEEN_NONCES = 256


def _sha256(data):
    return _hashlib.sha256(data).digest()


def hmac_sha256(key, msg):
    block_size = 64
    if len(key) > block_size:
        key = _sha256(key)
    if len(key) < block_size:
        key = key + (b"\x00" * (block_size - len(key)))
    o_pad = bytes([b ^ 0x5C for b in key])
    i_pad = bytes([b ^ 0x36 for b in key])
    return _sha256(o_pad + _sha256(i_pad + msg))


def hkdf_sha256(ikm, salt, info, length):
    if not salt:
        salt = b"\x00" * 32
    prk = hmac_sha256(salt, ikm)
    out = b""
    t = b""
    counter = 1
    while len(out) < length:
        t = hmac_sha256(prk, t + info + bytes([counter]))
        out += t
        counter += 1
    return out[:length]


def const_time_eq(a, b):
    if len(a) != len(b):
        return False
    diff = 0
    for i in range(len(a)):
        diff |= a[i] ^ b[i]
    return diff == 0


def _default_aes_ctr(key, iv, data):
    if _cryptolib is None:
        raise RuntimeError("ucryptolib is not available")
    if not data:
        return b""
    cipher = _cryptolib.aes(key, _cryptolib.MODE_CTR, iv)
    return cipher.encrypt(data)


def _ticks_entropy():
    if hasattr(_time, "ticks_us"):
        return _time.ticks_us()
    return int(_time.time() * 1000000)


class CryptoBox:
    """Device-side bidirectional authenticated encryption box."""

    def __init__(self, secret, replay_window=120, aes_ctr_fn=None):
        if isinstance(secret, str):
            secret_bytes = secret.encode("utf-8")
        else:
            secret_bytes = bytes(secret)
        if not secret_bytes:
            raise ValueError("secret must not be empty")

        self.replay_window = replay_window
        self._aes_ctr = aes_ctr_fn if aes_ctr_fn is not None else _default_aes_ctr

        self.d2s_enc = hkdf_sha256(secret_bytes, HKDF_SALT, INFO_D2S_ENC, 32)
        self.d2s_mac = hkdf_sha256(secret_bytes, HKDF_SALT, INFO_D2S_MAC, 32)
        self.s2d_enc = hkdf_sha256(secret_bytes, HKDF_SALT, INFO_S2D_ENC, 32)
        self.s2d_mac = hkdf_sha256(secret_bytes, HKDF_SALT, INFO_S2D_MAC, 32)

        self._nonce_counter = 0
        self._boot_seed = self._raw_random_bytes(16)
        self._seen_nonces = {}

    def _raw_random_bytes(self, n):
        out = bytearray(n)
        for i in range(n):
            out[i] = _random.getrandbits(8)
        return bytes(out)

    def _next_iv(self, now_ts):
        self._nonce_counter += 1
        mix = (
            self._boot_seed
            + _struct.pack(">QqQ", self._nonce_counter, now_ts, _ticks_entropy() & 0xFFFFFFFFFFFFFFFF)
            + self._raw_random_bytes(16)
        )
        return _sha256(mix)[:NONCE_SIZE]

    def _encrypt(self, enc_key, mac_key, topic, plaintext, now_ts, iv=None):
        if isinstance(topic, str):
            topic_bytes = topic.encode("utf-8")
        else:
            topic_bytes = bytes(topic)
        if iv is None:
            iv = self._next_iv(now_ts)
        if len(iv) != NONCE_SIZE:
            raise ValueError("invalid iv size")

        header = _struct.pack(">Bq", PROTO_VERSION, now_ts) + iv
        ciphertext = self._aes_ctr(enc_key, iv, plaintext)
        mac = hmac_sha256(mac_key, topic_bytes + b"\x00" + header + ciphertext)
        raw = header + ciphertext + mac
        b64 = _binascii.b2a_base64(raw)
        return b64.replace(b"\n", b"").replace(b"\r", b"")

    def _decrypt(self, enc_key, mac_key, topic, b64_payload, now_ts):
        if isinstance(topic, str):
            topic_bytes = topic.encode("utf-8")
        else:
            topic_bytes = bytes(topic)
        if isinstance(b64_payload, str):
            b64_payload = b64_payload.encode("utf-8")

        cleaned = b64_payload.strip()
        if not cleaned:
            raise ValueError("empty payload")
        try:
            raw = _binascii.a2b_base64(cleaned)
        except Exception:
            raise ValueError("invalid base64 payload")

        if len(raw) < MIN_ENVELOPE_SIZE:
            raise ValueError("envelope too short")

        ver, ts_sec = _struct.unpack(">Bq", raw[:9])
        if ver != PROTO_VERSION:
            raise ValueError("unsupported protocol version")

        body = raw[:-MAC_SIZE]
        got_mac = raw[-MAC_SIZE:]
        expected_mac = hmac_sha256(mac_key, topic_bytes + b"\x00" + body)
        if not const_time_eq(got_mac, expected_mac):
            raise ValueError("mac verification failed")

        if self.replay_window > 0:
            diff = now_ts - ts_sec
            if diff < 0:
                diff = -diff
            if diff > self.replay_window:
                raise ValueError("timestamp outside replay window")

        iv = raw[9:HEADER_SIZE]
        self._check_and_record_nonce(iv, now_ts)

        ciphertext = raw[HEADER_SIZE:-MAC_SIZE]
        return self._aes_ctr(enc_key, iv, ciphertext)

    def _check_and_record_nonce(self, iv, now_ts):
        # Prune expired nonces first
        window = self.replay_window if self.replay_window > 0 else 120
        expired = []
        for k, seen_ts in self._seen_nonces.items():
            if now_ts - seen_ts > window:
                expired.append(k)
        for k in expired:
            del self._seen_nonces[k]

        if iv in self._seen_nonces:
            raise ValueError("replayed nonce")

        if len(self._seen_nonces) >= MAX_SEEN_NONCES:
            # Drop oldest entry to bound embedded memory usage
            oldest_key = None
            oldest_ts = None
            for k, seen_ts in self._seen_nonces.items():
                if oldest_ts is None or seen_ts < oldest_ts:
                    oldest_ts = seen_ts
                    oldest_key = k
            if oldest_key is not None:
                del self._seen_nonces[oldest_key]

        self._seen_nonces[iv] = now_ts

    def encrypt_d2s(self, topic, plaintext, now_ts, iv=None):
        """Encrypt a message sent from Device to Server."""
        return self._encrypt(self.d2s_enc, self.d2s_mac, topic, plaintext, now_ts, iv=iv)

    def decrypt_s2d(self, topic, b64_payload, now_ts):
        """Decrypt a message received by Device from Server."""
        return self._decrypt(self.s2d_enc, self.s2d_mac, topic, b64_payload, now_ts)


def encode_sms_record(direction, req_id, timestamp, peer, content):
    """Encode SMS record for v1/sms/on_receive."""
    if direction not in (DIR_RECEIVE, DIR_SEND):
        raise ValueError("invalid direction")
    if timestamp < 0:
        raise ValueError("negative timestamp")
    peer_b = peer.encode("utf-8") if isinstance(peer, str) else bytes(peer)
    if len(peer_b) == 0 or len(peer_b) > 255:
        raise ValueError("invalid peer length")
    content_b = content.encode("utf-8") if isinstance(content, str) else bytes(content)
    if len(content_b) > MAX_CONTENT_LEN:
        raise ValueError("content too large")

    return (
        _struct.pack(">BQqB", direction, req_id, timestamp, len(peer_b))
        + peer_b
        + _struct.pack(">I", len(content_b))
        + content_b
    )


def decode_send_request(payload):
    """Decode v1/sms/send plaintext into (req_id, peer, content)."""
    if len(payload) < 9:
        raise ValueError("send request too short")
    req_id, peer_len = _struct.unpack(">QB", payload[:9])
    if peer_len == 0:
        raise ValueError("peer length must be positive")
    peer_end = 9 + peer_len
    content_len_end = peer_end + 4
    if content_len_end > len(payload):
        raise ValueError("truncated send request")

    content_len = _struct.unpack(">I", payload[peer_end:content_len_end])[0]
    if content_len > MAX_CONTENT_LEN:
        raise ValueError("content too large")
    if content_len_end + content_len != len(payload):
        raise ValueError("invalid content length")

    peer = payload[9:peer_end].decode("utf-8")
    content = payload[content_len_end:].decode("utf-8")
    return req_id, peer, content


def encode_send_result(req_id, ok, err_msg):
    """Encode v1/sms/send_result plaintext."""
    err_b = err_msg.encode("utf-8") if isinstance(err_msg, str) else bytes(err_msg)
    if len(err_b) > 1024:
        err_b = err_b[:1024]
    return _struct.pack(">QBH", req_id, 1 if ok else 0, len(err_b)) + err_b
