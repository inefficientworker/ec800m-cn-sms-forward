package main

import (
	"context"
	"crypto/tls"
	"errors"
	"flag"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"syscall"
	"time"

	"smsback/datastore"
	"smsback/httpapi"
	"smsback/mqttsrv"
	"smsback/web"

	mqtt "github.com/mochi-mqtt/server/v2"
	"github.com/mochi-mqtt/server/v2/hooks/auth"
	"github.com/mochi-mqtt/server/v2/listeners"
)

const version = "v0.0.0"

func main() {
	if err := run(); err != nil {
		fmt.Fprintf(os.Stderr, "fatal: %v\n", err)
		os.Exit(1)
	}
}

func run() error {
	var (
		showVersion bool
		configPath  string
	)
	flag.BoolVar(&showVersion, "v", false, "Show version")
	flag.StringVar(&configPath, "c", "config.json", "Config file path")
	flag.Parse()
	if showVersion {
		_, _ = os.Stdout.WriteString(version + "\n")
		return nil
	}

	cfg, err := parseConfig(configPath)
	if err != nil {
		return fmt.Errorf("parse config: %w", err)
	}

	output, closable, err := openLogOutput(cfg.Log.Output)
	if err != nil {
		return fmt.Errorf("open log output: %w", err)
	}
	if closable {
		defer output.Close()
	}
	logHandler := slog.NewJSONHandler(output, &slog.HandlerOptions{
		AddSource: true,
		Level:     slog.Level(cfg.Log.Level),
	})
	logger := slog.New(logHandler)

	dataStore, err := datastore.Open(cfg.Database)
	if err != nil {
		return fmt.Errorf("open database: %w", err)
	}
	defer dataStore.Close()

	ctx, cancel := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer cancel()

	hub := httpapi.NewEventHub()

	mqttHandler, err := mqttsrv.New(
		dataStore,
		logger,
		cfg.Password,
		cfg.ReplayWindow(),
		mqttsrv.Callbacks{
			OnSMSCreated: func(sms datastore.SMS, reqID uint64) {
				hub.Publish("sms_created", map[string]any{
					"sms":    sms,
					"req_id": reqID,
				})
			},
			OnSendResult: func(res mqttsrv.SendResult) {
				hub.Publish("send_result", res)
			},
			OnDeviceStatus: func(status mqttsrv.DeviceStatus) {
				hub.Publish("device_status", status)
			},
		},
	)
	if err != nil {
		return fmt.Errorf("create MQTT handler: %w", err)
	}
	mqttHandler.Start(ctx)
	defer mqttHandler.Close()

	mqttServer := mqtt.New(&mqtt.Options{
		InlineClient: true,
		Logger:       logger,
	})
	defer mqttServer.Close()

	listenerCfg := listeners.Config{
		ID:      "t1",
		Address: cfg.MQTT.Listen,
	}
	if cfg.MQTT.CertFile != "" || cfg.MQTT.KeyFile != "" {
		cert, err := tls.LoadX509KeyPair(cfg.MQTT.CertFile, cfg.MQTT.KeyFile)
		if err != nil {
			return fmt.Errorf("load mqtt tls cert: %w", err)
		}
		listenerCfg.TLSConfig = &tls.Config{
			Certificates: []tls.Certificate{cert},
			MinVersion:   tls.VersionTLS12,
		}
		logger.Info("mqtt tls enabled", "address", cfg.MQTT)
	}
	if err := mqttServer.AddListener(listeners.NewTCP(listenerCfg)); err != nil {
		return fmt.Errorf("add mqtt listener: %w", err)
	}

	if cfg.MQTT.Username != "" {
		if err := mqttServer.AddHook(mqttsrv.NewStaticAuthHook(cfg.MQTT.Username, cfg.MQTT.Password), nil); err != nil {
			return fmt.Errorf("add mqtt static auth hook: %w", err)
		}
	} else {
		if err := mqttServer.AddHook(new(auth.AllowHook), nil); err != nil {
			return fmt.Errorf("add mqtt allow hook: %w", err)
		}
	}
	if err := mqttServer.AddHook(mqttHandler, nil); err != nil {
		return fmt.Errorf("add sms mqtt hook: %w", err)
	}
	if err := mqttServer.Serve(); err != nil {
		return fmt.Errorf("serve MQTT: %w", err)
	}
	logger.Info("mqtt broker listening", "address", cfg.MQTT)

	httpListener, err := net.Listen("tcp", cfg.HTTP.Listen)
	if err != nil {
		return fmt.Errorf("listen for http: %w", err)
	}
	defer httpListener.Close()

	webFS, err := web.DistFS()
	if err != nil {
		return fmt.Errorf("load embedded web assets: %w", err)
	}

	mux := httpapi.NewMux(httpapi.Options{
		DataStore: dataStore,
		Logger:    logger,
		SendSMS: func(peer string, content string) (uint64, error) {
			return mqttHandler.SendSMS(mqttServer, peer, content)
		},
		DeviceStatus: mqttHandler.DeviceStatus,
		Hub:          hub,
		WebFS:        webFS,
		Username:     cfg.HTTP.Username,
		Password:     cfg.HTTP.Password,
	})

	httpServer := &http.Server{
		Handler:           mux,
		ReadHeaderTimeout: 10 * time.Second,
		BaseContext: func(net.Listener) context.Context {
			return ctx
		},
	}

	httpErrCh := make(chan error, 1)
	go func() {
		logger.Info("http server listening", "address", cfg.HTTP.Listen)
		err := httpServer.Serve(httpListener)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			httpErrCh <- fmt.Errorf("start HTTP server: %w", err)
			return
		}
		httpErrCh <- nil
	}()

	select {
	case <-ctx.Done():
		logger.Info("shutting down gracefully")
		shutdownCtx, cancelShutdown := context.WithTimeout(context.Background(), 5*time.Second)
		defer cancelShutdown()
		if err := httpServer.Shutdown(shutdownCtx); err != nil {
			logger.Error("shutdown http server failed", "err", err)
		}
	case err := <-httpErrCh:
		if err != nil {
			return fmt.Errorf("http serve: %w", err)
		}
	}

	return nil
}

func openLogOutput(logOutput string) (file *os.File, closable bool, err error) {
	switch logOutput {
	case "":
		return os.Stdout, false, nil
	case "stderr":
		return os.Stderr, false, nil
	default:
		file, err = os.OpenFile(logOutput, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o644)
		closable = true
		return
	}
}
