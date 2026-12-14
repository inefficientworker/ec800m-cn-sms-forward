# EC800M-CN-sms-forward

基于 **Quectel EC800M-CN (QuecPython)** + **BW16 Wi-Fi AT** + **Go (`smsback`)** 的端到端加密短信转发与 Web 管理网关。

## 硬件参数

- 底板：EC800M-CN GB
- 固件：QPY_OCPU_EC800M_CNGB_FW V002（MicroPython / Python 3.4）
- WiFi 模块：rtlduino-BW16-Kit_v1.2-FN4（固件 V4.18_P7.1.5）

## 安全与协议设计

- **双向加密认证**：`AES-256-CTR + HMAC-SHA256 (Encrypt-then-MAC)` + `HKDF-SHA256`（上下行独立派生 `d2s` / `s2d` 加密与认证密钥，防反射攻击）。
- **防篡改与防重放**：MAC 绑定 MQTT Topic、协议版本、UTC 时间戳、16 字节随机 IV 与密文；双向校验时间窗口（默认 ±120s）与 Nonce 防重缓存。
- **AT 串口安全传输**：加密信封经单行 Base64 编码后通过 MQTT 传输，避免 BW16 UART AT 指令因 `,`、`\r\n`、`\x00` 导致截断；同时支持可选 MQTT TLS 传输层开关。

## 快速开始

### 1. QuecPython 设备侧配置

复制 `secrets.example.py` 为 `secrets.py` 并填入真实配置（确保 `MQTT_SECRET` 与后端 `config.json` 的 `Password` 完全一致）：

```python
MQTT_BROKER = "192.168.1.111"
MQTT_BROKER_PORT = 1883
MQTT_SECRET = "replace-with-at-least-32-chars-random-secret"
```

将根目录下的 `main.py`、`bw16.py`、`crypto_proto.py`、`config.py`、`secrets.py` 同步到设备 `/usr`。

### 2. 使用 `make` 构建、测试与运行后端

准备后端配置文件：

```bash
cp smsback/config.example.json smsback/config.json
```

常用命令（在项目根目录执行）：

```bash
# 查看全部可用目标
make help

# 构建前端静态资源并打包嵌入 Go 单二进制（产物：smsback/smsback）
make build

# 运行前端类型检查、前端单元测试及 Go vet / race 测试
make test

# 构建并启动服务（默认加载 smsback/config.json，可用 CONFIG= 指定路径）
make run
# 示例：make run CONFIG=/path/to/config.json

# 清理编译产物
make clean
```

服务启动后，在浏览器访问 `http://<server>:8080` 并使用 `config.json` 中配置的 HTTP Basic Auth 账号登录即可使用。

# 许可证

[MIT 许可证](LICENCE)

# 广告

我使用我自己开发的 [open-quecpython-vscode](https://github.com/inefficientworker/open-quecpython-vscode) 插件编写的，欢迎体验。
