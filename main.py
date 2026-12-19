import queue
import sys

import dataCall
import log
import sms
import utime
from machine import UART

try:
    import uos
    if "usr" in uos.listdir("/") and "/usr" not in sys.path:
        sys.path.append("/usr")
except Exception:
    pass

import config
from bw16 import BW16_MQTT
from crypto_proto import (
    CryptoBox,
    DIR_RECEIVE,
    DIR_SEND,
    TOPIC_ON_RECEIVE,
    TOPIC_SEND_RESULT,
    TOPIC_SMS_SEND,
    decode_send_request,
    encode_send_result,
    encode_sms_record,
)

log.basicConfig(level=log.INFO)
app_log = log.getLogger("app")

callback_queue = queue.Queue(32)
SIM_SCAN_MAX_SLOTS = 50
BACKLOG_SCAN_INTERVAL_MS = 30000
CONCAT_TIMEOUT_MS = 60000
RECONNECT_BASE_DELAY_MS = 2000
RECONNECT_MAX_DELAY_MS = 30000


def utc_now():
    """Return current UTC Unix timestamp in seconds.

    utime.mktime(utime.localtime()) returns true UTC epoch seconds,
    whereas utime.time() returns seconds since boot.
    """
    return int(utime.mktime(utime.localtime()))


def parse_pdu_timestamp(time_str):
    """Parse SMSC timestamp from sms.decodePdu without regex.

    Expected formats like '26/12/13,21:15:30+32' or '2026/12/13,21:15:30+08'.
    Falls back to utc_now() if parsing fails.
    """
    if not time_str or not isinstance(time_str, str):
        return utc_now()
    try:
        s = time_str.strip().strip('"')
        comma = s.find(",")
        if comma == -1:
            return utc_now()
        date_part = s[:comma]
        time_tz = s[comma + 1:]

        d_parts = date_part.split("/")
        if len(d_parts) != 3:
            return utc_now()
        year = int(d_parts[0])
        if year < 100:
            year += 2000
        month = int(d_parts[1])
        day = int(d_parts[2])

        tz_sign = 0
        tz_pos = -1
        for sep, sign in (("+", 1), ("-", -1)):
            pos = time_tz.find(sep)
            if pos != -1:
                tz_pos = pos
                tz_sign = sign
                break

        if tz_pos != -1:
            time_part = time_tz[:tz_pos]
            tz_val = int(time_tz[tz_pos + 1:])
        else:
            time_part = time_tz
            tz_val = 0

        t_parts = time_part.split(":")
        if len(t_parts) != 3:
            return utc_now()
        hour = int(t_parts[0])
        minute = int(t_parts[1])
        second = int(t_parts[2])

        # Compute epoch for the parsed local wall-clock time using utime.mktime
        # Note: utime.mktime assumes the device's configured timezone.
        dev_tz_sec = utime.getTimeZone() * 3600
        mk_ts = int(utime.mktime((year, month, day, hour, minute, second, 0, 0)))
        if tz_sign != 0:
            # GSM PDU timezone is in quarter-hours (e.g. +32 => +8h); some builds emit hours (+08).
            if tz_val > 14:
                sms_tz_sec = tz_sign * tz_val * 900
            else:
                sms_tz_sec = tz_sign * tz_val * 3600
            # Adjust from device TZ to SMS TZ
            ts = mk_ts + dev_tz_sec - sms_tz_sec
        else:
            ts = mk_ts

        # Basic sanity check: after 2020-01-01
        if ts < 1577836800:
            return utc_now()
        return ts
    except Exception:
        return utc_now()


def receive_callback(args):
    """Minimal SMS arrival callback; offload reading/MQTT publishing to main loop."""
    try:
        index = args[1]
        callback_queue.put(index)
    except Exception as e:
        app_log.error("receive_callback error: {}".format(e))


# GSM 03.38 7-bit default alphabet (pure ASCII source for QuecPython without \u escapes)
# Each index 0x00..0x7F is a single ASCII byte; non-ASCII codepoints are mapped in _GSM7_NON_ASCII.
_GSM7_ASCII = (
    "@?$???????\n??\r??"
    "?_?????????\x1b????"
    " !\"#?%&'()*+,-./"
    "0123456789:;<=>?"
    "?ABCDEFGHIJKLMNO"
    "PQRSTUVWXYZ?????"
    "?abcdefghijklmno"
    "pqrstuvwxyz?????"
)

_GSM7_NON_ASCII = {
    0x01: b"\xc2\xa3",
    0x03: b"\xc2\xa5",
    0x04: b"\xc3\xa8",
    0x05: b"\xc3\xa9",
    0x06: b"\xc3\xb9",
    0x07: b"\xc3\xac",
    0x08: b"\xc3\xb2",
    0x09: b"\xc3\x87",
    0x0B: b"\xc3\x98",
    0x0C: b"\xc3\xb8",
    0x0E: b"\xc3\x85",
    0x0F: b"\xc3\xa5",
    0x10: b"\xce\x94",
    0x12: b"\xce\xa6",
    0x13: b"\xce\x93",
    0x14: b"\xce\x9b",
    0x15: b"\xce\xa9",
    0x16: b"\xce\xa0",
    0x17: b"\xce\xa8",
    0x18: b"\xce\xa3",
    0x19: b"\xce\x98",
    0x1A: b"\xce\x9e",
    0x1C: b"\xc3\x86",
    0x1D: b"\xc3\xa6",
    0x1E: b"\xc3\x9f",
    0x1F: b"\xc3\x89",
    0x24: b"\xc2\xa4",
    0x40: b"\xc2\xa1",
    0x5B: b"\xc3\x84",
    0x5C: b"\xc3\x96",
    0x5D: b"\xc3\x91",
    0x5E: b"\xc3\x9c",
    0x5F: b"\xc2\xa7",
    0x60: b"\xc2\xbf",
    0x7B: b"\xc3\xa4",
    0x7C: b"\xc3\xb6",
    0x7D: b"\xc3\xb1",
    0x7E: b"\xc3\xbc",
    0x7F: b"\xc3\xa0",
}

_GSM7_EXT = {
    0x14: b"^",
    0x28: b"{",
    0x29: b"}",
    0x2F: b"\\",
    0x3C: b"[",
    0x3D: b"~",
    0x3E: b"]",
    0x40: b"|",
    0x65: b"\xe2\x82\xac",
}


def decode_pdu_alphanumeric_sender(pdu):
    """Decode GSM-7 Alphanumeric TP-OA (TON=0x5) from an SMS-DELIVER hex PDU.

    QuecPython's sms.decodePdu() treats alphanumeric sender bytes as BCD digits
    and nibble-swaps them (e.g. 'giffgaff' becomes '7E4B9DC7E0B9DC').
    Returns the decoded sender string if TP-OA is alphanumeric, otherwise None.
    """
    if not pdu or not isinstance(pdu, str):
        return None
    try:
        s = pdu.strip()
        if len(s) < 10:
            return None
        smsc_len = int(s[0:2], 16)
        pos = (1 + smsc_len) * 2
        if pos + 6 > len(s):
            return None

        # Only apply to SMS-DELIVER (MTI bits 0..1 == 0)
        pdu_type = int(s[pos:pos + 2], 16)
        if (pdu_type & 0x03) != 0:
            return None
        pos += 2

        oa_len = int(s[pos:pos + 2], 16)
        toa = int(s[pos + 2:pos + 4], 16)
        # Type-of-Number bits 4..6 == 0b101 (0x50) indicates Alphanumeric (GSM-7)
        if (toa & 0x70) != 0x50 or oa_len == 0:
            return None

        oa_bytes_len = (oa_len + 1) // 2
        oa_start = pos + 4
        oa_end = oa_start + oa_bytes_len * 2
        if oa_end > len(s):
            return None

        raw = bytearray(oa_bytes_len)
        for i in range(oa_bytes_len):
            raw[i] = int(s[oa_start + i * 2:oa_start + i * 2 + 2], 16)

        num_chars = (oa_len * 4) // 7
        out = bytearray()
        escaped = False
        for i in range(num_chars):
            bit_pos = i * 7
            byte_idx = bit_pos // 8
            shift = bit_pos % 8
            val = (raw[byte_idx] >> shift) & 0x7F
            if shift > 1 and byte_idx + 1 < oa_bytes_len:
                val |= (raw[byte_idx + 1] << (8 - shift)) & 0x7F

            if escaped:
                out.extend(_GSM7_EXT.get(val, b" "))
                escaped = False
            elif val == 0x1B:
                escaped = True
            elif val in _GSM7_NON_ASCII:
                out.extend(_GSM7_NON_ASCII[val])
            else:
                out.append(ord(_GSM7_ASCII[val]))

        result = out.decode("utf-8").strip()
        return result if result else None
    except Exception:
        return None


def normalize_sms_text(text):
    """Ensure SMS text is valid UTF-8, converting raw ISO-8859-1 bytes (e.g. 0xA3 -> GBP).

    QuecPython's sms.decodePdu() can place raw Latin-1 bytes inside a MicroPython str
    for GSM-7 symbols in 0x80..0xFF (such as GBP = 0xA3). Preserves valid UTF-8 sequences.
    """
    if isinstance(text, bytes):
        raw = text
    else:
        raw = str(text).encode("utf-8")

    # Fast path: check if raw is already valid UTF-8
    out = bytearray()
    i = 0
    n = len(raw)
    changed = False
    while i < n:
        b0 = raw[i]
        if b0 < 0x80:
            out.append(b0)
            i += 1
            continue

        seq_len = 0
        if 0xC2 <= b0 <= 0xDF and i + 1 < n:
            b1 = raw[i + 1]
            if (b1 & 0xC0) == 0x80:
                seq_len = 2
        elif 0xE0 <= b0 <= 0xEF and i + 2 < n:
            b1 = raw[i + 1]
            b2 = raw[i + 2]
            if (b1 & 0xC0) == 0x80 and (b2 & 0xC0) == 0x80:
                if not (b0 == 0xE0 and b1 < 0xA0) and not (b0 == 0xED and b1 >= 0xA0):
                    seq_len = 3
        elif 0xF0 <= b0 <= 0xF4 and i + 3 < n:
            b1 = raw[i + 1]
            b2 = raw[i + 2]
            b3 = raw[i + 3]
            if (b1 & 0xC0) == 0x80 and (b2 & 0xC0) == 0x80 and (b3 & 0xC0) == 0x80:
                if not (b0 == 0xF0 and b1 < 0x90) and not (b0 == 0xF4 and b1 >= 0x90):
                    seq_len = 4

        if seq_len:
            out.extend(raw[i:i + seq_len])
            i += seq_len
        else:
            # Transcode single ISO-8859-1 byte (0x80..0xFF) to 2-byte UTF-8
            out.append(0xC0 | (b0 >> 6))
            out.append(0x80 | (b0 & 0x3F))
            changed = True
            i += 1

    if not changed and isinstance(text, str):
        return text
    return out.decode("utf-8")


def parse_pdu_concat_info(pdu):
    """Parse GSM 03.40 concatenated SMS UDH (IEI 0x00 or 0x08) from SMS-DELIVER hex PDU.

    Returns (ref, total, seq) if this PDU is part of a multi-part SMS, else None.
    """
    if not pdu or not isinstance(pdu, str):
        return None
    try:
        s = pdu.strip()
        if len(s) < 28:
            return None
        smsc_len = int(s[0:2], 16)
        pos = (1 + smsc_len) * 2
        if pos + 4 > len(s):
            return None

        pdu_type = int(s[pos:pos + 2], 16)
        # Must be SMS-DELIVER (MTI=0) with TP-UDHI bit (0x40) set
        if (pdu_type & 0x03) != 0 or (pdu_type & 0x40) == 0:
            return None
        pos += 2

        oa_len = int(s[pos:pos + 2], 16)
        oa_bytes = (oa_len + 1) // 2
        # Skip OA len (1B) + TOA (1B) + OA bytes + PID (1B) + DCS (1B) + SCTS (7B) + UDL (1B)
        udh_pos = pos + (2 + oa_bytes + 10) * 2
        if udh_pos + 2 > len(s):
            return None

        udhl = int(s[udh_pos:udh_pos + 2], 16)
        udh_data_start = udh_pos + 2
        if udh_data_start + udhl * 2 > len(s):
            return None

        off = 0
        while off + 2 <= udhl:
            ie_pos = udh_data_start + off * 2
            iei = int(s[ie_pos:ie_pos + 2], 16)
            iedl = int(s[ie_pos + 2:ie_pos + 4], 16)
            if off + 2 + iedl > udhl:
                break
            dpos = ie_pos + 4
            if iei == 0x00 and iedl == 3:
                ref = int(s[dpos:dpos + 2], 16)
                total = int(s[dpos + 2:dpos + 4], 16)
                seq = int(s[dpos + 4:dpos + 6], 16)
                if total > 1 and 1 <= seq <= total:
                    return ref, total, seq
            elif iei == 0x08 and iedl == 4:
                ref = int(s[dpos:dpos + 4], 16)
                total = int(s[dpos + 4:dpos + 6], 16)
                seq = int(s[dpos + 6:dpos + 8], 16)
                if total > 1 and 1 <= seq <= total:
                    return ref, total, seq
            off += 2 + iedl
        return None
    except Exception:
        return None


def read_sms_at(index):
    """Read SMS at SIM slot index, returning (sender, content, utc_ts, concat_info) or None."""
    # Prefer PDU decoding to recover original SMSC timestamp (important for offline backlog)
    try:
        pdu = sms.searchPduMsg(index)
        if isinstance(pdu, str) and len(pdu) > 0:
            pdu_len = sms.getPduLength(pdu)
            decoded = sms.decodePdu(pdu, pdu_len)
            if isinstance(decoded, tuple) and len(decoded) >= 3:
                alpha_sender = decode_pdu_alphanumeric_sender(pdu)
                sender = alpha_sender if alpha_sender else str(decoded[0]).strip()
                content = normalize_sms_text(decoded[1])
                ts = parse_pdu_timestamp(decoded[2])
                concat_info = parse_pdu_concat_info(pdu)
                if sender:
                    return sender, content, ts, concat_info
    except Exception as e:
        app_log.debug("PDU decode fallback for index {}: {}".format(index, e))

    try:
        msg = sms.searchTextMsg(index)
        if isinstance(msg, tuple) and len(msg) >= 2:
            sender = str(msg[0]).strip()
            content = normalize_sms_text(msg[1])
            if sender:
                return sender, content, utc_now(), None
    except Exception as e:
        app_log.error("searchTextMsg({}) error: {}".format(index, e))

    return None


def publish_encrypted(client, box, topic, plaintext, retries=3):
    for attempt in range(retries):
        now_ts = utc_now()
        wire = box.encrypt_d2s(topic, plaintext, now_ts)
        ok, res = client.mqtt_pub(topic, wire)
        if ok:
            return True
        app_log.warning("mqtt_pub {} attempt {} failed: {}".format(topic, attempt + 1, res))
        utime.sleep_ms(300)
    client.connected = False
    return False


def publish_sms_record(client, box, direction, req_id, ts, peer, content):
    record = encode_sms_record(direction, req_id, ts, peer, content)
    return publish_encrypted(client, box, TOPIC_ON_RECEIVE, record)


def publish_send_failure(client, box, req_id, err_msg):
    payload = encode_send_result(req_id, False, err_msg)
    return publish_encrypted(client, box, TOPIC_SEND_RESULT, payload)


class ConcatAssembler:
    """Reassembles multi-part concatenated SMS segments before publishing."""

    def __init__(self, timeout_ms=CONCAT_TIMEOUT_MS):
        self.timeout_ms = timeout_ms
        # key: (sender, ref, total) -> dict(parts, indices, ts, first_seen)
        self._groups = {}

    def add(self, index, sender, content, ts, concat_info):
        ref, total, seq = concat_info
        key = (sender, ref, total)
        entry = self._groups.get(key)
        if entry is None:
            entry = {
                "parts": {},
                "indices": [],
                "ts": ts,
                "first_seen": utime.ticks_ms(),
            }
            self._groups[key] = entry

        entry["parts"][seq] = content
        if index not in entry["indices"]:
            entry["indices"].append(index)
        if ts < entry["ts"]:
            entry["ts"] = ts

        if len(entry["parts"]) >= total:
            full = "".join(entry["parts"][s] for s in range(1, total + 1))
            return key, (sender, full, entry["ts"], list(entry["indices"]))
        return key, None

    def mark_done(self, key):
        if key in self._groups:
            del self._groups[key]

    def has_index(self, index):
        for entry in self._groups.values():
            if index in entry["indices"]:
                return True
        return False

    def collect_expired(self):
        now = utime.ticks_ms()
        ready = []
        for key, entry in list(self._groups.items()):
            if utime.ticks_diff(now, entry["first_seen"]) >= self.timeout_ms:
                sender = key[0]
                seqs = sorted(entry["parts"].keys())
                full = "".join(entry["parts"][s] for s in seqs)
                ready.append((key, (sender, full, entry["ts"], list(entry["indices"]))))
        return ready


def _delete_sim_indices(indices):
    for idx in indices:
        del_ret = sms.deleteMsg(idx)
        if del_ret != 0:
            app_log.warning("deleteMsg({}) returned {}".format(idx, del_ret))


def _publish_and_cleanup_group(assembler, key, assembled, client, box, label):
    sender, full_content, ts, indices = assembled
    ok = publish_sms_record(client, box, DIR_RECEIVE, 0, ts, sender, full_content)
    if not ok:
        app_log.error("failed to publish {} sms indices={}, keeping in SIM".format(label, indices))
        return False
    _delete_sim_indices(indices)
    assembler.mark_done(key)
    app_log.info("forwarded {} sms indices={} peer={} len={}".format(label, indices, sender, len(full_content)))
    return True


def flush_expired_concat(assembler, client, box):
    for key, assembled in assembler.collect_expired():
        if not _publish_and_cleanup_group(assembler, key, assembled, client, box, "partial-concat"):
            break


def process_sim_index(index, client, box, assembler):
    """Read one SIM SMS slot, reassemble long SMS if needed, and delete only on publish success."""
    item = read_sms_at(index)
    if item is None:
        return False

    sender, content, ts, concat_info = item
    if concat_info is not None:
        key, assembled = assembler.add(index, sender, content, ts, concat_info)
        if assembled is None:
            app_log.info(
                "buffered concat sms idx={} peer={} part={}/{} ref={}".format(
                    index, sender, concat_info[2], concat_info[1], concat_info[0]
                )
            )
            return True
        return _publish_and_cleanup_group(assembler, key, assembled, client, box, "concat")

    ok = publish_sms_record(client, box, DIR_RECEIVE, 0, ts, sender, content)
    if not ok:
        app_log.error("failed to publish incoming sms index={}, keeping in SIM".format(index))
        return False

    _delete_sim_indices([index])
    app_log.info("forwarded and deleted incoming sms index={} peer={}".format(index, sender))
    return True


def drain_sim_backlog(client, box, assembler):
    """Forward any SMS stored on SIM (e.g. received while offline or prior publish failed)."""
    flush_expired_concat(assembler, client, box)

    nums = sms.getMsgNums()
    if not isinstance(nums, int) or nums <= 0:
        return

    app_log.info("draining {} stored sms from SIM".format(nums))
    processed = 0
    for idx in range(SIM_SCAN_MAX_SLOTS):
        if processed >= nums:
            break
        if assembler.has_index(idx):
            processed += 1
            continue
        item = read_sms_at(idx)
        if item is None:
            continue
        processed += 1
        sender, content, ts, concat_info = item
        if concat_info is not None:
            key, assembled = assembler.add(idx, sender, content, ts, concat_info)
            if assembled is not None:
                if not _publish_and_cleanup_group(assembler, key, assembled, client, box, "backlog-concat"):
                    break
            continue

        ok = publish_sms_record(client, box, DIR_RECEIVE, 0, ts, sender, content)
        if ok:
            _delete_sim_indices([idx])
            app_log.info("drained backlog sms idx={} peer={}".format(idx, sender))
        else:
            app_log.warning("backlog publish failed at idx={}, stopping drain".format(idx))
            break


def handle_send_request(raw_b64, client, box):
    try:
        plaintext = box.decrypt_s2d(TOPIC_SMS_SEND, raw_b64, utc_now())
        req_id, peer, content = decode_send_request(plaintext)
    except Exception as e:
        app_log.error("reject send request: {}".format(e))
        return

    app_log.info("sending sms req_id={} peer={}".format(req_id, peer))
    try:
        ret = sms.sendPduMsg(peer, content, "UCS2")
    except Exception as e:
        app_log.error("sendPduMsg exception req_id={}: {}".format(req_id, e))
        publish_send_failure(client, box, req_id, "sendPduMsg exception: {}".format(e))
        return

    if ret == 0:
        sent_ts = utc_now()
        ok = publish_sms_record(client, box, DIR_SEND, req_id, sent_ts, peer, content)
        if ok:
            app_log.info("sent sms and reported req_id={} peer={}".format(req_id, peer))
        else:
            app_log.error("sms sent but failed to report req_id={}".format(req_id))
    else:
        err_msg = "sms.sendPduMsg returned {}".format(ret)
        app_log.error("send failed req_id={}: {}".format(req_id, err_msg))
        publish_send_failure(client, box, req_id, err_msg)


def connect_and_subscribe(client):
    ok, result = client.ensure_ready()
    if not ok:
        return False, "bw16 sync: " + result

    if config.WIFI_SSID and config.WIFI_SSID != "Default_AP":
        ok, result = client.ensure_wifi(config.WIFI_SSID, config.WIFI_PASSWORD)
        if not ok:
            return False, "connect wifi: " + result

    ok, result = client.mqtt_connect(
        config.MQTT_BROKER,
        config.MQTT_BROKER_PORT,
        client_id=config.MQTT_CLIENT_ID,
        user=config.MQTT_USER,
        password=config.MQTT_PASS,
        ssl=config.MQTT_SSL,
    )
    if not ok:
        return False, "connect broker: " + result

    ok, result = client.mqtt_sub(TOPIC_SMS_SEND)
    if not ok:
        return False, "subscribe " + TOPIC_SMS_SEND + ": " + result

    return True, "ok"


def disable_cellular_data():
    """Disable QuecPython auto-dial / auto-reconnect to avoid roaming data charges.

    SMS on EC800M-CN uses 4G NAS/SGs signaling and does not require an active dataCall PDP.
    """

    need_cfg = True
    try:
        import ujson
        with open("/usr/datacall_config.json", "r") as f:
            cfg = ujson.loads(f.read())
        p1 = cfg.get("1", {}) if isinstance(cfg, dict) else {}
        if p1.get("autoActivate") == 0 and p1.get("autoConnect") == 0:
            need_cfg = False
    except Exception:
        pass

    try:
        if need_cfg:
            dataCall.setAutoActivate(1, 0)
            dataCall.setAutoConnect(1, 0)
            app_log.info("persisted dataCall autoActivate=0 autoConnect=0 for profile 1")

        info = dataCall.getInfo(1, 0)
        pdp_active = (
            isinstance(info, tuple)
            and len(info) >= 3
            and isinstance(info[2], list)
            and len(info[2]) > 0
            and info[2][0] == 1
        )
        if pdp_active:
            ret = dataCall.deactivate(1)
            app_log.info("deactivated cellular PDP profile 1 (ret={})".format(ret))
    except Exception as e:
        app_log.warning("disable_cellular_data error: {}".format(e))


def main():
    app_log.info("QuecPython SMS forwarder starting")
    disable_cellular_data()
    box = CryptoBox(config.MQTT_SECRET, replay_window=config.REPLAY_WINDOW_SEC)

    uart = UART(UART.UART2, 115200, 8, 0, 1, 0)
    utime.sleep_ms(100)
    client = BW16_MQTT(uart)

    for _ in range(10):
        if sms.setSaveLoc("SM", "SM", "SM") == 0:
            break
        utime.sleep_ms(500)
    sms.setCallback(receive_callback)

    delay_ms = RECONNECT_BASE_DELAY_MS
    while True:
        ok, res = connect_and_subscribe(client)
        if ok:
            app_log.info("MQTT connected and subscribed to {}".format(TOPIC_SMS_SEND))
            break
        app_log.error("{}, retrying in {}ms".format(res, delay_ms))
        utime.sleep_ms(delay_ms)
        delay_ms = min(delay_ms * 2, RECONNECT_MAX_DELAY_MS)

    assembler = ConcatAssembler()
    drain_sim_backlog(client, box, assembler)
    last_scan = utime.ticks_ms()
    reconnect_delay = RECONNECT_BASE_DELAY_MS

    while True:
        if not client.connected:
            app_log.warning("MQTT disconnected, attempting reconnect...")
            ok, res = client.reconnect()
            if ok:
                app_log.info("MQTT reconnected")
                reconnect_delay = RECONNECT_BASE_DELAY_MS
                drain_sim_backlog(client, box, assembler)
            else:
                app_log.error("reconnect failed: {}".format(res))
                utime.sleep_ms(reconnect_delay)
                reconnect_delay = min(reconnect_delay * 2, RECONNECT_MAX_DELAY_MS)
                continue

        for topic, msg in client.poll_messages():
            if topic == TOPIC_SMS_SEND:
                handle_send_request(msg, client, box)
            else:
                app_log.debug("unknown topic: {}".format(topic))

        while not callback_queue.empty():
            index = callback_queue.get()
            process_sim_index(index, client, box, assembler)

        flush_expired_concat(assembler, client, box)

        now_ticks = utime.ticks_ms()
        if utime.ticks_diff(now_ticks, last_scan) >= BACKLOG_SCAN_INTERVAL_MS:
            last_scan = now_ticks
            drain_sim_backlog(client, box, assembler)

        utime.sleep_ms(100)


if __name__ == "__main__":
    try:
        main()
    except Exception as e:
        app_log.error("fatal: {}".format(e))
