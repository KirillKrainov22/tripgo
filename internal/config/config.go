package config

import (
	"fmt"
	"log/slog"
	"net"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"
)

type Config struct {
	BrokerLoopbackHost         string
	PushTransport              string
	BrokerReconnectInterval    time.Duration
	Brokers                    []string
	EventsTopic                string
	CommandsTopic              string
	DLQTopic                   string
	ConsumerGroup              string
	BrokerTimeout              time.Duration
	ConsumerWorkers            int
	HTTPAddr                   string
	GRPCAddr                   string
	PushGRPCAddr               string
	LogLevel                   slog.Level
	ShutdownTimeout            time.Duration
	HTTPReadTimeout            time.Duration
	HTTPReadHeaderTimeout      time.Duration
	HTTPWriteTimeout           time.Duration
	HTTPIdleTimeout            time.Duration
	IdempotencyTTL             time.Duration
	IdempotencyCleanupInterval time.Duration

	DatabaseURL             string
	DatabaseMaxConns        int32
	DatabaseMinConns        int32
	DatabaseConnectTimeout  time.Duration
	DatabaseQueryTimeout    time.Duration
	DatabaseTxTimeout       time.Duration
	DatabaseMaxConnLifetime time.Duration

	PositionCheckInterval time.Duration
	PositionStaleAfter    time.Duration
	PositionWorkers       int
	PositionQueueSize     int
	PositionScanBatchSize int
	PushHTTPURL           string
	PushRequestTimeout    time.Duration
}

func Load() (Config, error) {
	var cfg Config
	var err error

	cfg.HTTPAddr, err = address("HTTP_ADDR")
	if err != nil {
		return Config{}, err
	}

	level, err := required("LOG_LEVEL")
	if err != nil {
		return Config{}, err
	}
	if err := cfg.LogLevel.UnmarshalText([]byte(level)); err != nil {
		return Config{}, fmt.Errorf("LOG_LEVEL: %w", err)
	}

	cfg.DatabaseURL, err = required("DATABASE_URL")
	if err != nil {
		return Config{}, err
	}

	for _, setting := range []struct {
		name string
		dest *time.Duration
	}{
		{"SHUTDOWN_TIMEOUT", &cfg.ShutdownTimeout},
		{"HTTP_READ_TIMEOUT", &cfg.HTTPReadTimeout},
		{"HTTP_READ_HEADER_TIMEOUT", &cfg.HTTPReadHeaderTimeout},
		{"HTTP_WRITE_TIMEOUT", &cfg.HTTPWriteTimeout},
		{"HTTP_IDLE_TIMEOUT", &cfg.HTTPIdleTimeout},
		{"IDEMPOTENCY_TTL", &cfg.IdempotencyTTL},
		{"IDEMPOTENCY_CLEANUP_INTERVAL", &cfg.IdempotencyCleanupInterval},
		{"DATABASE_CONNECT_TIMEOUT", &cfg.DatabaseConnectTimeout},
		{"DATABASE_QUERY_TIMEOUT", &cfg.DatabaseQueryTimeout},
		{"DATABASE_TX_TIMEOUT", &cfg.DatabaseTxTimeout},
		{"DATABASE_MAX_CONN_LIFETIME", &cfg.DatabaseMaxConnLifetime},
		{"POSITION_CHECK_INTERVAL", &cfg.PositionCheckInterval},
		{"POSITION_STALE_AFTER", &cfg.PositionStaleAfter},
		{"PUSH_REQUEST_TIMEOUT", &cfg.PushRequestTimeout},
		{"BROKER_REQUEST_TIMEOUT", &cfg.BrokerTimeout},
		{"BROKER_RECONNECT_INTERVAL", &cfg.BrokerReconnectInterval},
	} {
		value, err := required(setting.name)
		if err != nil {
			return Config{}, err
		}
		duration, err := time.ParseDuration(value)
		if err != nil {
			return Config{}, fmt.Errorf("%s: %w", setting.name, err)
		}
		if duration <= 0 {
			return Config{}, fmt.Errorf("%s: must be greater than zero", setting.name)
		}
		*setting.dest = duration
	}
	if cfg.DatabaseTxTimeout < cfg.DatabaseQueryTimeout {
		return Config{}, fmt.Errorf("DATABASE_TX_TIMEOUT: must not be less than DATABASE_QUERY_TIMEOUT")
	}

	cfg.DatabaseMaxConns, err = integer("DATABASE_MAX_CONNS")
	if err != nil {
		return Config{}, err
	}
	if cfg.DatabaseMaxConns <= 0 {
		return Config{}, fmt.Errorf("DATABASE_MAX_CONNS: must be greater than zero")
	}
	cfg.DatabaseMinConns, err = integer("DATABASE_MIN_CONNS")
	if err != nil {
		return Config{}, err
	}
	if cfg.DatabaseMinConns < 0 || cfg.DatabaseMinConns > cfg.DatabaseMaxConns {
		return Config{}, fmt.Errorf("DATABASE_MIN_CONNS: must be between zero and DATABASE_MAX_CONNS")
	}

	workers, err := integer("POSITION_WORKERS")
	if err != nil {
		return Config{}, err
	}
	if workers <= 0 {
		return Config{}, fmt.Errorf("POSITION_WORKERS: must be greater than zero")
	}
	cfg.PositionWorkers = int(workers)
	queueSize, err := integer("POSITION_QUEUE_SIZE")
	if err != nil {
		return Config{}, err
	}
	if queueSize <= 0 {
		return Config{}, fmt.Errorf("POSITION_QUEUE_SIZE: must be greater than zero")
	}
	cfg.PositionQueueSize = int(queueSize)
	batchSize, err := integer("POSITION_SCAN_BATCH_SIZE")
	if err != nil {
		return Config{}, err
	}
	if batchSize <= 0 {
		return Config{}, fmt.Errorf("POSITION_SCAN_BATCH_SIZE: must be greater than zero")
	}
	cfg.PositionScanBatchSize = int(batchSize)

	for _, setting := range []struct {
		name string
		dest *string
	}{{"GRPC_ADDR", &cfg.GRPCAddr}, {"PUSH_GRPC_ADDR", &cfg.PushGRPCAddr}} {
		value, err := address(setting.name)
		if err != nil {
			return Config{}, err
		}
		*setting.dest = value
	}
	if err := cfg.loadPush(); err != nil {
		return Config{}, err
	}
	if err := cfg.loadBroker(); err != nil {
		return Config{}, err
	}

	return cfg, nil
}

func required(name string) (string, error) {
	value, ok := os.LookupEnv(name)
	if !ok || strings.TrimSpace(value) == "" {
		return "", fmt.Errorf("%s: required environment variable is missing or empty", name)
	}
	return value, nil
}

func integer(name string) (int32, error) {
	value, err := required(name)
	if err != nil {
		return 0, err
	}
	number, err := strconv.ParseInt(value, 10, 32)
	if err != nil {
		return 0, fmt.Errorf("%s: expected a 32-bit integer", name)
	}
	return int32(number), nil
}

func (cfg *Config) loadBroker() error {
	cfg.BrokerLoopbackHost = os.Getenv("BROKER_LOOPBACK_HOST")
	for _, setting := range []struct {
		name string
		dest *string
	}{{"TRIP_EVENTS_TOPIC", &cfg.EventsTopic}, {"TRIP_COMMANDS_TOPIC", &cfg.CommandsTopic}, {"TRIP_COMMANDS_DLQ_TOPIC", &cfg.DLQTopic}, {"CONSUMER_GROUP", &cfg.ConsumerGroup}} {
		value, err := required(setting.name)
		if err != nil {
			return err
		}
		*setting.dest = value
	}
	brokers, err := required("BROKER_BROKERS")
	if err != nil {
		return err
	}
	cfg.Brokers = strings.Split(brokers, ",")
	for _, broker := range cfg.Brokers {
		if _, _, err := net.SplitHostPort(broker); err != nil {
			return fmt.Errorf("BROKER_BROKERS: invalid address %q", broker)
		}
	}
	workers, err := integer("CONSUMER_WORKERS")
	if err != nil {
		return err
	}
	if workers <= 0 {
		return fmt.Errorf("CONSUMER_WORKERS: must be positive")
	}
	cfg.ConsumerWorkers = int(workers)
	return nil
}

func (cfg *Config) loadPush() error {
	value, err := required("PUSH_TRANSPORT")
	if err != nil {
		return err
	}
	switch value {
	case "grpc":
	case "http":
		cfg.PushHTTPURL, err = required("PUSH_HTTP_URL")
		if err != nil {
			return err
		}
		address, err := url.Parse(cfg.PushHTTPURL)
		if err != nil || address.Host == "" || (address.Scheme != "http" && address.Scheme != "https") {
			return fmt.Errorf("PUSH_HTTP_URL: expected an http or https URL")
		}
	default:
		return fmt.Errorf("PUSH_TRANSPORT: expected grpc or http")
	}
	cfg.PushTransport = value
	return nil
}

func address(name string) (string, error) {
	value, err := required(name)
	if err != nil {
		return "", err
	}
	_, port, err := net.SplitHostPort(value)
	if err != nil {
		return "", fmt.Errorf("%s: expected host:port", name)
	}
	number, err := strconv.ParseUint(port, 10, 16)
	if err != nil || number == 0 {
		return "", fmt.Errorf("%s: port must be an integer between 1 and 65535", name)
	}
	return value, nil
}
