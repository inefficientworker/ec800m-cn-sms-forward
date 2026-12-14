package main

import (
	"cmp"
	"encoding/json/jsontext"
	"encoding/json/v2"
	"errors"
	"fmt"
	"log/slog"
	"os"
	"strings"
	"time"
)

func parseConfig(path string) (Config, error) {
	file, err := os.Open(path)
	if err != nil {
		return Config{}, err
	}
	defer file.Close()
	var cfg Config
	err = json.UnmarshalRead(file, &cfg, json.RejectUnknownMembers(true))
	if err != nil {
		return Config{}, err
	}
	cfg.Database = cmp.Or(cfg.Database, "sms.db")
	cfg.HTTP.Listen = cmp.Or(cfg.HTTP.Listen, ":8080")
	cfg.MQTT.Listen = cmp.Or(cfg.MQTT.Listen, ":1883")
	if cfg.ReplayWindowSeconds <= 0 {
		cfg.ReplayWindowSeconds = 120
	}
	if cfg.Password == "" {
		return Config{}, errors.New("Password (shared MQTT encryption secret) must not be empty")
	}
	return cfg, nil
}

type Config struct {
	Log                 ConfigLog  `json:"log,omitempty"`
	Database            string     `json:"database,omitempty"`
	HTTP                ConfigHTTP `json:"http,omitempty"`
	MQTT                ConfigMQTT `json:"mqtt,omitempty"`
	Password            string     `json:"password"`
	ReplayWindowSeconds int        `json:"replayWindowSeconds,omitempty"`
}

func (c Config) ReplayWindow() time.Duration {
	if c.ReplayWindowSeconds <= 0 {
		return 120 * time.Second
	}
	return time.Duration(c.ReplayWindowSeconds) * time.Second
}

type LogLevel slog.Level

func (l LogLevel) MarshalJSONTo(encoder *jsontext.Encoder) error {
	var str string
	switch slog.Level(l) {
	case slog.LevelDebug:
		str = "debug"
	case slog.LevelInfo:
		str = "info"
	case slog.LevelWarn:
		str = "warn"
	case slog.LevelError:
		str = "error"
	default:
		return errors.New("unknown log level")
	}
	return json.MarshalEncode(encoder, &str)
}

func (l *LogLevel) UnmarshalJSONFrom(decoder *jsontext.Decoder) error {
	var str string
	if err := json.UnmarshalDecode(decoder, &str); err != nil {
		return err
	}
	switch strings.ToLower(strings.TrimSpace(str)) {
	case "", "info":
		*l = LogLevel(slog.LevelInfo)
	case "debug":
		*l = LogLevel(slog.LevelDebug)
	case "warn":
		*l = LogLevel(slog.LevelWarn)
	case "error":
		*l = LogLevel(slog.LevelError)
	default:
		return fmt.Errorf("unknown log level: %s", str)
	}
	return nil
}

type ConfigLog struct {
	Level  LogLevel `json:"level,omitempty"`
	Output string   `json:"output,omitempty"`
}

type ConfigHTTP struct {
	Listen   string `json:"listen"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
}

type ConfigMQTT struct {
	Listen   string `json:"listen"`
	Username string `json:"username,omitempty"`
	Password string `json:"password,omitempty"`
	CertFile string `json:"certFile,omitempty"`
	KeyFile  string `json:"keyFile,omitempty"`
}
