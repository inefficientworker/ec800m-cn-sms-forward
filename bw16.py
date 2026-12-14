try:
    import utime as _time
except ImportError:
    import time as _time


def _ticks_ms():
    if hasattr(_time, "ticks_ms"):
        return _time.ticks_ms()
    return int(_time.time() * 1000)


def _ticks_diff(a, b):
    if hasattr(_time, "ticks_diff"):
        return _time.ticks_diff(a, b)
    return a - b


def _sleep_ms(ms):
    if hasattr(_time, "sleep_ms"):
        _time.sleep_ms(ms)
    else:
        _time.sleep(ms / 1000.0)


def _extract_cmd_name(cmd):
    s = cmd.strip()
    if not s.startswith("AT+"):
        return ""
    body = s[3:]
    for sep in ("=", "?"):
        pos = body.find(sep)
        if pos != -1:
            body = body[:pos]
    return body.strip()


def _is_query_cmd(cmd):
    return cmd.strip().endswith("?")


def _is_digits(s):
    if not s:
        return False
    for ch in s:
        if ch < "0" or ch > "9":
            return False
    return True


def _has_reboot_banner(text):
    if "arch:RTL8720D" in text or "company:Ai-Thinker" in text:
        return True
    for line in text.replace("\r", "\n").split("\n"):
        if line.strip() == "ready":
            return True
    return False


def _has_cmd_error_code(cmd_name, text):
    """Detect Ai-Thinker Combo-AT numeric error lines like '+MQTTSUB:199'."""
    if not cmd_name:
        return False
    prefix = "+" + cmd_name + ":"
    for raw_line in text.replace("\r", "\n").split("\n"):
        line = raw_line.strip()
        if line.startswith(prefix):
            val = line[len(prefix):].strip()
            if _is_digits(val) and int(val) != 0:
                return True
    return False


def _has_ok_line(text):
    for line in text.replace("\r", "\n").split("\n"):
        if line.strip() == "OK":
            return True
    return False


def _looks_like_legacy_mqtt_msg(line):
    """Distinguish '+MQTT:<topic>,<len>,<payload>' from 'AT+MQTT?' query lines."""
    if not line.startswith(b"+MQTT:"):
        return False
    first_comma = line.find(b",", 6)
    if first_comma == -1:
        return False
    second_comma = line.find(b",", first_comma + 1)
    if second_comma == -1:
        return False
    len_text = line[first_comma + 1:second_comma].decode("utf-8", "ignore").strip()
    return _is_digits(len_text)


class BW16_MQTT:
    MAX_RX_BUF = 16384
    URC_EVENT_PREFIX = b"+EVENT:MQTT_SUB,"
    URC_LEGACY_PREFIX = b"+MQTT:"

    def __init__(self, uart):
        self.uart = uart
        self.rx_buf = b""
        self.connected = False
        self.wifi_connected = False
        self._synced = False
        self._wifi_cfg = None
        self._conn_cfg = None
        self._subscriptions = []

    def _drain_uart(self):
        n = self.uart.any()
        if n:
            chunk = self.uart.read(n)
            if chunk:
                self.rx_buf += chunk
                if len(self.rx_buf) > self.MAX_RX_BUF:
                    # Keep the newest tail to prevent unbounded memory growth
                    self.rx_buf = self.rx_buf[-self.MAX_RX_BUF:]

    def _drain_quiet(self, quiet_ms=150, max_ms=1500):
        """Drain incoming UART bytes until quiet for quiet_ms (e.g. boot banner)."""
        drained = b""
        start = _ticks_ms()
        last_rx = start
        while _ticks_diff(_ticks_ms(), start) < max_ms:
            n = self.uart.any()
            if n:
                chunk = self.uart.read(n)
                if chunk:
                    drained += chunk
                    last_rx = _ticks_ms()
                    continue
            if _ticks_diff(_ticks_ms(), last_rx) >= quiet_ms:
                break
            _sleep_ms(10)
        if drained:
            self._salvage_urcs(drained)
        return drained

    def _check_disconnect_events(self, raw_bytes):
        if (
            b"+EVENT:MQTT_DISCONNECT" in raw_bytes
            or b"MQTTDISCONN" in raw_bytes
            or b"MQTT:DISCONN" in raw_bytes
        ):
            self.connected = False
        if (
            b"+EVENT:WIFI_DISCONNECT" in raw_bytes
            or b"arch:RTL8720D" in raw_bytes
            or b"company:Ai-Thinker" in raw_bytes
        ):
            self.connected = False
            self.wifi_connected = False
            if b"arch:RTL8720D" in raw_bytes or b"company:Ai-Thinker" in raw_bytes:
                self._synced = False

    def _salvage_urcs(self, raw_resp):
        """Preserve interleaved incoming MQTT message URCs and track disconnect state."""
        self._check_disconnect_events(raw_resp)
        if self.URC_EVENT_PREFIX not in raw_resp and self.URC_LEGACY_PREFIX not in raw_resp:
            return
        for line in raw_resp.split(b"\r\n"):
            if line.startswith(self.URC_EVENT_PREFIX) or _looks_like_legacy_mqtt_msg(line):
                self.rx_buf += line + b"\r\n"

    def _send_cmd(self, cmd, wait_ok="OK", timeout_ms=3000):
        """Send an AT command and wait for wait_ok, ERROR, numeric error, or reboot.

        Returns:
            (ok, response_text)
        """
        # Preserve any already-arrived URC lines in rx_buf
        self._drain_uart()

        cmd_name = "" if _is_query_cmd(cmd) else _extract_cmd_name(cmd)
        self.uart.write((cmd + "\r\n").encode("utf-8"))

        buf = b""
        start = _ticks_ms()
        err_seen_at = None

        while _ticks_diff(_ticks_ms(), start) < timeout_ms:
            n = self.uart.any()
            if n:
                chunk = self.uart.read(n)
                if chunk:
                    buf += chunk
                    text = buf.decode("utf-8", "ignore")

                    if wait_ok == "OK":
                        if _has_ok_line(text):
                            self._salvage_urcs(buf)
                            return True, text
                    elif wait_ok and wait_ok in text:
                        self._salvage_urcs(buf)
                        return True, text

                    if _has_reboot_banner(text):
                        extra = self._drain_quiet(quiet_ms=120, max_ms=500)
                        if extra:
                            buf += extra
                            text = buf.decode("utf-8", "ignore")
                        self.connected = False
                        self.wifi_connected = False
                        self._synced = False
                        self._salvage_urcs(buf)
                        return False, "BW16 rebooted: " + text

                    if "ERROR" in text:
                        self._salvage_urcs(buf)
                        return False, text

                    if err_seen_at is None and _has_cmd_error_code(cmd_name, text):
                        err_seen_at = _ticks_ms()

            if err_seen_at is not None and _ticks_diff(_ticks_ms(), err_seen_at) >= 80:
                self._salvage_urcs(buf)
                return False, buf.decode("utf-8", "ignore")

            _sleep_ms(10)

        self._salvage_urcs(buf)
        return False, buf.decode("utf-8", "ignore")

    def _wait_event(self, success_tokens, fail_tokens, timeout_ms=10000):
        """Wait for an asynchronous +EVENT:... URC from BW16."""
        buf = b""
        start = _ticks_ms()
        while _ticks_diff(_ticks_ms(), start) < timeout_ms:
            n = self.uart.any()
            if n:
                chunk = self.uart.read(n)
                if chunk:
                    buf += chunk
                    text = buf.decode("utf-8", "ignore")

                    for tok in success_tokens:
                        if tok in text:
                            self._salvage_urcs(buf)
                            return True, text

                    if _has_reboot_banner(text):
                        extra = self._drain_quiet(quiet_ms=120, max_ms=500)
                        if extra:
                            buf += extra
                            text = buf.decode("utf-8", "ignore")
                        self.connected = False
                        self.wifi_connected = False
                        self._synced = False
                        self._salvage_urcs(buf)
                        return False, "BW16 rebooted: " + text

                    for tok in fail_tokens:
                        if tok in text:
                            self._salvage_urcs(buf)
                            return False, text
            _sleep_ms(10)

        self._salvage_urcs(buf)
        return False, buf.decode("utf-8", "ignore")

    def ensure_ready(self, retries=8):
        """Drain any startup banner and verify BW16 responds to AT."""
        self._drain_quiet(quiet_ms=150, max_ms=1500)
        last_res = ""
        for _ in range(retries):
            ok, res = self._send_cmd("AT", timeout_ms=800)
            if ok:
                if not self._synced:
                    # Best-effort disable command echo for cleaner responses
                    self._send_cmd("ATE0", timeout_ms=500)
                    self._synced = True
                return True, "ready"
            last_res = res
            _sleep_ms(300)
        return False, "AT sync failed: " + last_res

    def _is_wifi_joined(self, ssid):
        ok, res = self._send_cmd("AT+WJAP?", timeout_ms=1500)
        if not ok:
            return False
        if "+WJAP:0" in res or "0.0.0.0" in res:
            return False
        return ssid in res

    def _join_wifi_cmd(self, cmd, ssid, timeout_ms):
        ok, res = self._send_cmd(cmd, timeout_ms=15000)
        if not ok:
            return False, res
        if "+EVENT:WIFI_GOT_IP" in res:
            return True, res
        got_ok, wait_res = self._wait_event(
            ("+EVENT:WIFI_GOT_IP",),
            ("+EVENT:WIFI_DISCONNECT", "ERROR"),
            timeout_ms=timeout_ms,
        )
        if got_ok:
            return True, res + wait_res
        # Some builds return OK after already obtaining IP without extra URC
        if self._is_wifi_joined(ssid):
            return True, res + wait_res
        return False, res + wait_res

    def ensure_wifi(self, ssid, password, timeout_ms=15000):
        """Ensure BW16 is in STA mode and connected to the target Wi-Fi AP."""
        self._wifi_cfg = (ssid, password)

        ok, res = self.ensure_ready()
        if not ok:
            self.wifi_connected = False
            return False, res

        if self._is_wifi_joined(ssid):
            self.wifi_connected = True
            return True, "already connected"

        ok, res = self._send_cmd("AT+WMODE=1,0", timeout_ms=2000)
        if not ok:
            ok, res = self._send_cmd("AT+WMODE=1,1", timeout_ms=2000)
            if not ok:
                self.wifi_connected = False
                return False, "WMODE failed: " + res

        # Ai-Thinker BW16 Combo-AT uses comma-separated unquoted args; fallback to quoted if syntax rejected.
        cmd_unquoted = "AT+WJAP={},{}".format(ssid, password)
        ok, res = self._join_wifi_cmd(cmd_unquoted, ssid, timeout_ms)
        if ok:
            self.wifi_connected = True
            return True, res

        if "BW16 rebooted" not in res and ("ERROR" in res or "+WJAP:" in res or " " in ssid):
            cmd_quoted = 'AT+WJAP="{}","{}"'.format(ssid, password)
            ok, res = self._join_wifi_cmd(cmd_quoted, ssid, timeout_ms)
            if ok:
                self.wifi_connected = True
                return True, res

        self.wifi_connected = False
        return False, "WJAP failed: " + res

    def _is_mqtt_connected_query(self):
        ok, res = self._send_cmd("AT+MQTT?", timeout_ms=1500)
        return ok and "+MQTT:1," in res

    def mqtt_connect(self, host, port=1883, client_id="bw16_node", user="", password="", ssl=False):
        self._conn_cfg = (host, port, client_id, user, password, ssl)

        if not self._synced:
            ok, res = self.ensure_ready()
            if not ok:
                self.connected = False
                return False, "Sync failed: " + res

        # BW16 V4.18 firmware sets the MQTT CONNECT password flag even when unset,
        # which strict MQTT 3.1.1 brokers (mochi-mqtt) reject with:
        # "protocol violation: password flag set but no value".
        # Always pass non-empty credentials (ignored by broker when anonymous auth is enabled).
        effective_user = user if user else "bw16"
        effective_pass = password if password else "bw16"

        conn_type = 2 if ssl else 1
        steps = [
            "AT+MQTT=1,{}".format(host),
            "AT+MQTT=2,{}".format(port),
            "AT+MQTT=3,{}".format(conn_type),
            "AT+MQTT=4,{}".format(client_id),
            "AT+MQTT=5,{}".format(effective_user),
            "AT+MQTT=6,{}".format(effective_pass),
        ]

        for i, cmd in enumerate(steps):
            ok, res = self._send_cmd(cmd)
            if not ok and i == 0 and "BW16 rebooted" not in res:
                # Clear a potentially stale MQTT session before retrying config
                self._send_cmd("AT+MQTTDISCONN", timeout_ms=1000)
                ok, res = self._send_cmd(cmd)
            if not ok:
                self.connected = False
                return False, "Config failed ({}): {}".format(cmd, res)

        ok, res = self._send_cmd("AT+MQTT", timeout_ms=8000)
        if not ok:
            self.connected = False
            return False, "Connect cmd failed: " + res

        if "+EVENT:MQTT_CONNECT" not in res:
            ev_ok, ev_res = self._wait_event(
                ("+EVENT:MQTT_CONNECT",),
                ("+EVENT:MQTT_DISCONNECT", "+EVENT:WIFI_DISCONNECT", "ERROR"),
                timeout_ms=10000,
            )
            if not ev_ok and not self._is_mqtt_connected_query():
                self.connected = False
                return False, "Wait MQTT_CONNECT failed: " + ev_res
            res = res + ev_res

        # Brief settle time before issuing AT+MQTTSUB
        _sleep_ms(50)
        self.connected = True
        return True, res

    def mqtt_disconnect(self):
        self.connected = False
        return self._send_cmd("AT+MQTTDISCONN", timeout_ms=3000)

    def mqtt_sub(self, topic, qos=0):
        ok, res = self._send_cmd("AT+MQTTSUB={},{}".format(topic, qos), timeout_ms=5000)
        if ok:
            entry = (topic, qos)
            if entry not in self._subscriptions:
                self._subscriptions.append(entry)
        else:
            self.connected = False
        return ok, res

    def reconnect(self):
        if self._conn_cfg is None:
            return False, "no previous connection config"

        ok, res = self.ensure_ready()
        if not ok:
            return False, res

        if self._wifi_cfg is not None and not self.wifi_connected:
            ssid, wifi_pwd = self._wifi_cfg
            ok, res = self.ensure_wifi(ssid, wifi_pwd)
            if not ok:
                return False, res

        host, port, client_id, user, password, ssl = self._conn_cfg
        ok, res = self.mqtt_connect(host, port, client_id=client_id, user=user, password=password, ssl=ssl)
        if not ok:
            return False, res
        for topic, qos in self._subscriptions:
            sub_ok, sub_res = self._send_cmd("AT+MQTTSUB={},{}".format(topic, qos), timeout_ms=5000)
            if not sub_ok:
                self.connected = False
                return False, "resubscribe {} failed: {}".format(topic, sub_res)
        return True, "reconnected"

    def mqtt_pub(self, topic, payload, qos=0, retain=0):
        raw = payload.encode("utf-8") if isinstance(payload, str) else bytes(payload)
        use_raw = (
            len(raw) > 180
            or b"," in raw
            or b"\r" in raw
            or b"\n" in raw
            or b"\x00" in raw
            or b'"' in raw
        )
        if use_raw:
            ok, res = self._send_cmd(
                "AT+MQTTPUBRAW={},{},{},{}".format(topic, qos, retain, len(raw)),
                wait_ok=">",
                timeout_ms=3000,
            )
            if not ok:
                if "CLOSED" in res or "DISCONN" in res or "BW16 rebooted" in res or "+MQTTPUBRAW:" in res:
                    self.connected = False
                return False, res
            self.uart.write(raw)
            buf = b""
            start = _ticks_ms()
            err_seen_at = None
            while _ticks_diff(_ticks_ms(), start) < 5000:
                n = self.uart.any()
                if n:
                    chunk = self.uart.read(n)
                    if chunk:
                        buf += chunk
                        text = buf.decode("utf-8", "ignore")
                        if _has_ok_line(text):
                            self._salvage_urcs(buf)
                            return True, text
                        if _has_reboot_banner(text):
                            self.connected = False
                            self.wifi_connected = False
                            self._synced = False
                            self._salvage_urcs(buf)
                            return False, "BW16 rebooted: " + text
                        if "ERROR" in text:
                            self._salvage_urcs(buf)
                            return False, text
                        if err_seen_at is None and _has_cmd_error_code("MQTTPUBRAW", text):
                            err_seen_at = _ticks_ms()
                if err_seen_at is not None and _ticks_diff(_ticks_ms(), err_seen_at) >= 80:
                    self.connected = False
                    self._salvage_urcs(buf)
                    return False, buf.decode("utf-8", "ignore")
                _sleep_ms(10)
            self._salvage_urcs(buf)
            return False, buf.decode("utf-8", "ignore")

        text_payload = raw.decode("utf-8")
        ok, res = self._send_cmd(
            "AT+MQTTPUB={},{},{},{}".format(topic, qos, retain, text_payload),
            timeout_ms=4000,
        )
        if not ok and ("CLOSED" in res or "DISCONN" in res or "BW16 rebooted" in res or "+MQTTPUB:" in res):
            self.connected = False
        return ok, res

    def _find_next_urc(self):
        """Find earliest incoming MQTT URC header in rx_buf, returning (idx, prefix_len) or (-1, 0)."""
        ev_idx = self.rx_buf.find(self.URC_EVENT_PREFIX)
        leg_idx = self.rx_buf.find(self.URC_LEGACY_PREFIX)
        if ev_idx == -1 and leg_idx == -1:
            return -1, 0
        if ev_idx != -1 and (leg_idx == -1 or ev_idx < leg_idx):
            return ev_idx, len(self.URC_EVENT_PREFIX)
        return leg_idx, len(self.URC_LEGACY_PREFIX)

    def poll_messages(self):
        """Poll and parse incoming +EVENT:MQTT_SUB,topic,len,payload or +MQTT:topic,len,payload frames.

        Returns:
            list of (topic_str, payload_bytes)
        """
        self._drain_uart()
        messages = []

        while self.rx_buf:
            idx, prefix_len = self._find_next_urc()
            if idx == -1:
                self._check_disconnect_events(self.rx_buf)
                # Keep at most last 32 bytes in case "+EVENT:MQTT_SUB," is split across reads
                if len(self.rx_buf) > 32:
                    last_nl = self.rx_buf.rfind(b"\r\n")
                    if last_nl != -1:
                        self.rx_buf = self.rx_buf[last_nl + 2:]
                    else:
                        self.rx_buf = self.rx_buf[-32:]
                break

            if idx > 0:
                prefix = self.rx_buf[:idx]
                self._check_disconnect_events(prefix)
                self.rx_buf = self.rx_buf[idx:]

            # Locate the two header commas: <prefix><topic>,<len>,<payload>
            first_comma = self.rx_buf.find(b",", prefix_len)
            if first_comma == -1:
                break
            second_comma = self.rx_buf.find(b",", first_comma + 1)
            if second_comma == -1:
                break

            topic_bytes = self.rx_buf[prefix_len:first_comma]
            len_bytes = self.rx_buf[first_comma + 1:second_comma]
            try:
                expected_len = int(len_bytes.decode("utf-8").strip())
            except ValueError:
                # Malformed header (or non-message +MQTT: line); skip past this line
                nl = self.rx_buf.find(b"\r\n")
                if nl == -1:
                    break
                self.rx_buf = self.rx_buf[nl + 2:]
                continue

            payload_start = second_comma + 1
            payload_end = payload_start + expected_len
            if len(self.rx_buf) < payload_end:
                # Wait for remaining bytes from UART
                break

            payload = self.rx_buf[payload_start:payload_end]
            self.rx_buf = self.rx_buf[payload_end:]
            if self.rx_buf.startswith(b"\r\n"):
                self.rx_buf = self.rx_buf[2:]
            elif self.rx_buf.startswith(b"\n"):
                self.rx_buf = self.rx_buf[1:]

            topic_str = topic_bytes.decode("utf-8", "ignore").strip()
            messages.append((topic_str, payload))

        return messages
