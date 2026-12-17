package mqttsrv

import (
	"bytes"
	"context"
	"crypto/sha256"
	"crypto/subtle"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"slices"
	"sync"
	"sync/atomic"
	"time"

	"smsback/datastore"
	"smsback/jsontypes"

	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/packets"
)

const (
	TopicSendSMS    = "v1/sms/send"
	TopicOnReceive  = "v1/sms/on_receive"
	TopicSendResult = "v1/sms/send_result"

	MaxContentLen = 65535
)

type SendResult struct {
	ReqID uint64 `json:"req_id"`
	OK    bool   `json:"ok"`
	Error string `json:"error,omitempty"`
}

type DeviceStatus struct {
	Online   bool     `json:"online"`
	Clients  []string `json:"clients"`
	LastSeen int64    `json:"last_seen"`
}

type Callbacks struct {
	OnSMSCreated   func(sms datastore.SMS, reqID uint64)
	OnSendResult   func(result SendResult)
	OnDeviceStatus func(status DeviceStatus)
}

type inboundEvent struct {
	topic     string
	plaintext []byte
}

type MqttServer struct {
	done      chan struct{}
	dataStore *datastore.DataStore
	pending   chan inboundEvent
	crypto    *CryptoBox
	callbacks Callbacks
	reqSeq    atomic.Uint64

	clientMu        sync.RWMutex
	connectedClient map[string]*mqtt.Client
	lastSeen        int64

	mqtt.HookBase
	closeOnce sync.Once
}

func New(dataStore *datastore.DataStore, logger *slog.Logger, secret string, replayWindow time.Duration, callbacks Callbacks) (*MqttServer, error) {
	box, err := NewCryptoBox(secret, replayWindow)
	if err != nil {
		return nil, err
	}
	s := &MqttServer{
		done:            make(chan struct{}),
		dataStore:       dataStore,
		pending:         make(chan inboundEvent, 128),
		crypto:          box,
		callbacks:       callbacks,
		connectedClient: make(map[string]*mqtt.Client),
	}
	s.Log = logger
	s.reqSeq.Store(uint64(time.Now().UnixMilli()) << 12)
	return s, nil
}

func (m *MqttServer) Start(ctx context.Context) {
	go m.eventLoop(ctx)
	go m.cleanupLoop(ctx)
}

func (m *MqttServer) Close() error {
	var did bool
	m.closeOnce.Do(func() {
		close(m.done)
		did = true
	})
	if !did {
		return os.ErrClosed
	}
	return nil
}

func (m *MqttServer) ID() string {
	return "sms-hook"
}

func (m *MqttServer) Provides(b byte) bool {
	return b == mqtt.OnPublish || b == mqtt.OnConnect || b == mqtt.OnDisconnect
}

func (m *MqttServer) DeviceStatus() DeviceStatus {
	m.clientMu.RLock()
	defer m.clientMu.RUnlock()
	clients := make([]string, 0, len(m.connectedClient))
	for id := range m.connectedClient {
		clients = append(clients, id)
	}
	slices.Sort(clients)
	return DeviceStatus{
		Online:   len(clients) > 0,
		Clients:  clients,
		LastSeen: m.lastSeen,
	}
}

func (m *MqttServer) emitDeviceStatus() {
	if m.callbacks.OnDeviceStatus != nil {
		m.callbacks.OnDeviceStatus(m.DeviceStatus())
	}
}

func (m *MqttServer) OnConnect(client *mqtt.Client, pk packets.Packet) error {
	if client.Net.Inline {
		return nil
	}
	m.clientMu.Lock()
	m.connectedClient[client.ID] = client
	m.lastSeen = time.Now().UTC().Unix()
	m.clientMu.Unlock()
	m.Log.Info("mqtt device connected", "client_id", client.ID)
	m.emitDeviceStatus()
	return nil
}

func (m *MqttServer) OnDisconnect(client *mqtt.Client, err error, expire bool) {
	if client.Net.Inline {
		return
	}
	m.clientMu.Lock()
	stale := true
	if cur, ok := m.connectedClient[client.ID]; ok && cur == client {
		delete(m.connectedClient, client.ID)
		stale = false
	}
	m.lastSeen = time.Now().UTC().Unix()
	m.clientMu.Unlock()
	if stale {
		m.Log.Info("mqtt stale device disconnected", "client_id", client.ID, "err", err)
		return
	}
	m.Log.Info("mqtt device disconnected", "client_id", client.ID, "err", err)
	m.emitDeviceStatus()
}

func (m *MqttServer) OnPublish(client *mqtt.Client, packet packets.Packet) (packets.Packet, error) {
	select {
	case <-m.done:
		return packet, packets.ErrRejectPacket
	default:
	}

	if packet.TopicName != TopicOnReceive && packet.TopicName != TopicSendResult {
		return packet, nil
	}

	decrypted, err := m.crypto.DecryptD2S(packet.TopicName, packet.Payload)
	if err != nil {
		m.Log.Warn("reject mqtt packet: decrypt failed", "client_id", client.ID, "topic", packet.TopicName, "err", err)
		return packet, packets.ErrRejectPacket
	}

	m.clientMu.Lock()
	m.lastSeen = time.Now().UTC().Unix()
	m.clientMu.Unlock()

	select {
	case m.pending <- inboundEvent{topic: packet.TopicName, plaintext: decrypted}:
	default:
		m.Log.Error("reject mqtt packet: pending queue full", "client_id", client.ID, "topic", packet.TopicName)
		return packet, packets.ErrRejectPacket
	}

	return packet, nil
}

func (m *MqttServer) cleanupLoop(ctx context.Context) {
	ticker := time.NewTicker(time.Minute)
	defer ticker.Stop()
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.done:
			return
		case <-ticker.C:
			m.crypto.CleanupExpired()
		}
	}
}

func (m *MqttServer) eventLoop(ctx context.Context) {
	for {
		select {
		case <-ctx.Done():
			return
		case <-m.done:
			return
		case ev := <-m.pending:
			switch ev.topic {
			case TopicOnReceive:
				sms, reqID, err := DecodeSMSRecord(ev.plaintext)
				if err != nil {
					m.Log.ErrorContext(ctx, "decode sms record failed", "err", err)
					continue
				}
				stored, err := m.dataStore.Insert(ctx, sms)
				if err != nil {
					m.Log.ErrorContext(ctx, "insert sms failed", "err", err)
					continue
				}
				m.Log.InfoContext(ctx, "stored sms", "id", stored.ID, "direction", stored.Direction.String(), "peer", stored.Peer.String())
				if m.callbacks.OnSMSCreated != nil {
					m.callbacks.OnSMSCreated(stored, reqID)
				}
				if stored.Direction == datastore.Send && reqID != 0 && m.callbacks.OnSendResult != nil {
					m.callbacks.OnSendResult(SendResult{ReqID: reqID, OK: true})
				}

			case TopicSendResult:
				res, err := DecodeSendResult(ev.plaintext)
				if err != nil {
					m.Log.ErrorContext(ctx, "decode send result failed", "err", err)
					continue
				}
				m.Log.InfoContext(ctx, "received send result", "req_id", res.ReqID, "ok", res.OK, "err", res.Error)
				if m.callbacks.OnSendResult != nil {
					m.callbacks.OnSendResult(res)
				}
			}
		}
	}
}

// SendSMS encrypts and publishes a send-SMS request over MQTT, returning its correlation reqID.
func (m *MqttServer) SendSMS(server *mqtt.Server, peer string, content string) (uint64, error) {
	dialPeer, err := jsontypes.ValidateDialPeer(peer)
	if err != nil {
		return 0, fmt.Errorf("validate dial peer: %w", err)
	}
	reqID := m.reqSeq.Add(1)
	plain, err := EncodeSendRequest(reqID, dialPeer, content)
	if err != nil {
		return 0, fmt.Errorf("encode send request: %w", err)
	}
	wire, err := m.crypto.EncryptS2D(TopicSendSMS, plain)
	if err != nil {
		return 0, fmt.Errorf("encrypt send request: %w", err)
	}
	if err := server.Publish(TopicSendSMS, wire, false, 0); err != nil {
		return 0, fmt.Errorf("publish send request: %w", err)
	}
	return reqID, nil
}

// DecodeSMSRecord parses the binary v1/sms/on_receive plaintext frame:
// dir(1B) | req_id(8B BE) | time(8B BE) | peer_len(1B) | peer | content_len(4B BE) | content
func DecodeSMSRecord(data []byte) (datastore.SMS, uint64, error) {
	reader := bytes.NewReader(data)
	var dirByte uint8
	if err := binary.Read(reader, binary.BigEndian, &dirByte); err != nil {
		return datastore.SMS{}, 0, fmt.Errorf("direction: %w", err)
	}
	if dirByte != 0 && dirByte != 1 {
		return datastore.SMS{}, 0, fmt.Errorf("invalid direction byte: %d", dirByte)
	}

	var reqID uint64
	if err := binary.Read(reader, binary.BigEndian, &reqID); err != nil {
		return datastore.SMS{}, 0, fmt.Errorf("req_id: %w", err)
	}

	var ts int64
	if err := binary.Read(reader, binary.BigEndian, &ts); err != nil {
		return datastore.SMS{}, 0, fmt.Errorf("time: %w", err)
	}
	if ts < 0 {
		return datastore.SMS{}, 0, fmt.Errorf("negative timestamp: %d", ts)
	}

	var peerLen uint8
	if err := binary.Read(reader, binary.BigEndian, &peerLen); err != nil {
		return datastore.SMS{}, 0, fmt.Errorf("peer length: %w", err)
	}
	if peerLen == 0 {
		return datastore.SMS{}, 0, errors.New("peer length must be positive")
	}

	peerBytes := make([]byte, peerLen)
	if _, err := io.ReadFull(reader, peerBytes); err != nil {
		return datastore.SMS{}, 0, fmt.Errorf("peer: %w", err)
	}
	normalizedPeer, err := jsontypes.NormalizePeer(string(peerBytes))
	if err != nil {
		return datastore.SMS{}, 0, fmt.Errorf("normalize peer: %w", err)
	}

	var contentLen uint32
	if err := binary.Read(reader, binary.BigEndian, &contentLen); err != nil {
		return datastore.SMS{}, 0, fmt.Errorf("content length: %w", err)
	}
	if contentLen > MaxContentLen {
		return datastore.SMS{}, 0, fmt.Errorf("content length %d exceeds max %d", contentLen, MaxContentLen)
	}

	contentBytes := make([]byte, contentLen)
	if _, err := io.ReadFull(reader, contentBytes); err != nil {
		return datastore.SMS{}, 0, fmt.Errorf("content: %w", err)
	}
	if reader.Len() != 0 {
		return datastore.SMS{}, 0, fmt.Errorf("unexpected trailing bytes: %d", reader.Len())
	}

	sms := datastore.SMS{
		Direction: datastore.ParseDirection(int(dirByte)),
		Time:      jsontypes.Time(time.Unix(ts, 0).UTC()),
		Peer:      jsontypes.PhoneNumber(normalizedPeer),
		Content:   string(contentBytes),
	}
	return sms, reqID, nil
}

// EncodeSendRequest encodes the binary v1/sms/send plaintext frame:
// req_id(8B BE) | peer_len(1B) | peer | content_len(4B BE) | content
func EncodeSendRequest(reqID uint64, peer string, content string) ([]byte, error) {
	if len(peer) == 0 || len(peer) > 255 {
		return nil, errors.New("invalid peer length")
	}
	if len(content) > MaxContentLen {
		return nil, errors.New("content too large")
	}
	buf := bytes.NewBuffer(make([]byte, 0, 8+1+len(peer)+4+len(content)))
	_ = binary.Write(buf, binary.BigEndian, reqID)
	_ = buf.WriteByte(byte(len(peer)))
	_, _ = buf.WriteString(peer)
	_ = binary.Write(buf, binary.BigEndian, uint32(len(content)))
	_, _ = buf.WriteString(content)
	return buf.Bytes(), nil
}

// DecodeSendResult parses the binary v1/sms/send_result plaintext frame:
// req_id(8B BE) | ok(1B) | err_len(2B BE) | err_msg
func DecodeSendResult(data []byte) (SendResult, error) {
	reader := bytes.NewReader(data)
	var reqID uint64
	if err := binary.Read(reader, binary.BigEndian, &reqID); err != nil {
		return SendResult{}, fmt.Errorf("req_id: %w", err)
	}
	var okByte uint8
	if err := binary.Read(reader, binary.BigEndian, &okByte); err != nil {
		return SendResult{}, fmt.Errorf("ok: %w", err)
	}
	var errLen uint16
	if err := binary.Read(reader, binary.BigEndian, &errLen); err != nil {
		return SendResult{}, fmt.Errorf("err_len: %w", err)
	}
	if errLen > 2048 {
		return SendResult{}, fmt.Errorf("err_len too large: %d", errLen)
	}
	errBytes := make([]byte, errLen)
	if _, err := io.ReadFull(reader, errBytes); err != nil {
		return SendResult{}, fmt.Errorf("err_msg: %w", err)
	}
	if reader.Len() != 0 {
		return SendResult{}, fmt.Errorf("unexpected trailing bytes: %d", reader.Len())
	}
	return SendResult{
		ReqID: reqID,
		OK:    okByte != 0,
		Error: string(errBytes),
	}, nil
}

// StaticAuthHook enforces username/password authentication on non-inline MQTT clients.
type StaticAuthHook struct {
	mqtt.HookBase
	wantUser [32]byte
	wantPass [32]byte
}

func NewStaticAuthHook(username, password string) *StaticAuthHook {
	return &StaticAuthHook{
		wantUser: sha256.Sum256([]byte(username)),
		wantPass: sha256.Sum256([]byte(password)),
	}
}

func (h *StaticAuthHook) ID() string {
	return "static-auth"
}

func (h *StaticAuthHook) Provides(b byte) bool {
	return b == mqtt.OnConnectAuthenticate || b == mqtt.OnACLCheck
}

func (h *StaticAuthHook) OnConnectAuthenticate(cl *mqtt.Client, pk packets.Packet) bool {
	if cl.Net.Inline {
		return true
	}
	gotUser := sha256.Sum256(pk.Connect.Username)
	gotPass := sha256.Sum256(pk.Connect.Password)
	userOK := subtle.ConstantTimeCompare(gotUser[:], h.wantUser[:])
	passOK := subtle.ConstantTimeCompare(gotPass[:], h.wantPass[:])
	return userOK&passOK == 1
}

func (h *StaticAuthHook) OnACLCheck(cl *mqtt.Client, topic string, write bool) bool {
	return true
}
