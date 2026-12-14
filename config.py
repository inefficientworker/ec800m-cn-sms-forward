# 默认配置，本地敏感值请在 secrets.py 中覆盖
WIFI_SSID = "Default_AP"
WIFI_PASSWORD = "12345678"
WIFI_PASS = WIFI_PASSWORD

MQTT_BROKER = "192.168.1.100"
MQTT_BROKER_PORT = 1883
MQTT_CLIENT_ID = "quec_bw16_01"
MQTT_USER = ""
MQTT_PASS = ""
MQTT_SSL = False

# 必须与 smsback config.json 中的 Password 保持一致（建议 >= 32 字符高熵随机串）
MQTT_SECRET = "change-me-to-a-strong-shared-secret"
REPLAY_WINDOW_SEC = 120

# 尝试加载本地敏感配置覆盖默认值
try:
    from secrets import *  # noqa: F403
except ImportError:
    pass

# 兼容 WIFI_PASS / WIFI_PASSWORD 两种命名
if "WIFI_PASSWORD" in globals() and WIFI_PASSWORD != "12345678":
    WIFI_PASS = WIFI_PASSWORD
elif "WIFI_PASS" in globals() and WIFI_PASS != "12345678":
    WIFI_PASSWORD = WIFI_PASS

# 兼容 secrets.py 中使用 MQTT_PASSWORD 的写法：
# - 未配置 MQTT_USER 且 MQTT_SECRET 仍为默认占位值时，视为与 smsback config.json 的 password 对应的加密密钥
# - 已配置 MQTT_USER 且 MQTT_PASS 为空时，视为 Broker 登录密码
if "MQTT_PASSWORD" in globals() and MQTT_PASSWORD:
    if MQTT_USER and not MQTT_PASS:
        MQTT_PASS = MQTT_PASSWORD
    elif MQTT_SECRET == "change-me-to-a-strong-shared-secret" and not MQTT_USER:
        MQTT_SECRET = MQTT_PASSWORD
